package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var userenv = windows.NewLazySystemDLL("userenv.dll")

func profile(name string) (*windows.SID, func() error, error) {
	create := userenv.NewProc("CreateAppContainerProfile")
	remove := userenv.NewProc("DeleteAppContainerProfile")
	if err := errors.Join(create.Find(), remove.Find()); err != nil {
		return nil, nil, err
	}
	var sid *windows.SID
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return nil, nil, err
	}
	hr, _, _ := create.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(p)), 0, 0, uintptr(unsafe.Pointer(&sid)))
	runtime.KeepAlive(p)
	if hr != 0 {
		return nil, nil, fmt.Errorf("CreateAppContainerProfile HRESULT %#x", uint32(hr))
	}
	return sid, func() error {
		defer windows.FreeSid(sid)
		hr, _, _ := remove.Call(uintptr(unsafe.Pointer(p)))
		if hr != 0 {
			return fmt.Errorf("DeleteAppContainerProfile %s HRESULT %#x", name, uint32(hr))
		}
		return nil
	}, nil
}

// Set protected ACLs only on empty, freshly created fixture directories.
// The original runtime, host settings and user files are never re-permissioned.
func restrict(path, owner, grants string, writable bool) error {
	sddl := "D:P(A;OICI;FA;;;" + owner + ")" + grants
	flags := windows.SECURITY_INFORMATION(windows.DACL_SECURITY_INFORMATION | windows.PROTECTED_DACL_SECURITY_INFORMATION)
	if writable {
		sddl += "S:(ML;OICI;NW;;;LW)"
		flags |= windows.LABEL_SECURITY_INFORMATION
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	var label *windows.ACL
	if writable {
		label, _, err = sd.SACL()
		if err != nil {
			return err
		}
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, flags, nil, nil, dacl, label)
}

// Windows SDK SECURITY_CAPABILITIES. Only the network comparison grants internetClient.
type securityCapabilities struct {
	sid             *windows.SID
	capabilities    *windows.SIDAndAttributes
	count, reserved uint32
}

func launch(dir, executable, args string, env []string, sid *windows.SID, lpac, internet bool) error {
	const (
		securityCaps   = 0x20009 // PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES
		packagesPolicy = 0x2000f // PROC_THREAD_ATTRIBUTE_ALL_APPLICATION_PACKAGES_POLICY
	)
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return err
	}
	defer attrs.Delete()
	caps := securityCapabilities{sid: sid}
	if internet {
		client, err := windows.CreateWellKnownSid(windows.WinCapabilityInternetClientSid)
		if err != nil {
			return err
		}
		caps.capabilities = &windows.SIDAndAttributes{Sid: client, Attributes: windows.SE_GROUP_ENABLED}
		caps.count = 1
	}
	if err := attrs.Update(securityCaps, unsafe.Pointer(&caps), unsafe.Sizeof(caps)); err != nil {
		return fmt.Errorf("security capabilities: %w", err)
	}
	optOut := uint32(1)
	if lpac {
		if err := attrs.Update(packagesPolicy, unsafe.Pointer(&optOut), unsafe.Sizeof(optOut)); err != nil {
			return fmt.Errorf("LPAC opt-out: %w", err)
		}
	}

	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return err
	}

	app, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	line, err := windows.UTF16PtrFromString(filepath.Base(executable) + " " + args)
	if err != nil {
		return err
	}
	var environment []uint16
	for _, item := range env {
		entry, err := windows.UTF16FromString(item)
		if err != nil {
			return err
		}
		environment = append(environment, entry...)
	}
	environment = append(environment, 0)
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED |
		windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT
	if err := windows.CreateProcess(app, line, nil, nil, false, flags, &environment[0], cwd, &si.StartupInfo, &pi); err != nil {
		return fmt.Errorf("create isolated process: %w", err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	// No code runs before containment. No retries outside the sandbox.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		windows.TerminateProcess(pi.Process, 1)
		return fmt.Errorf("assign job: %w", err)
	}
	if err := checkToken(pi.Process, sid); err != nil {
		return err
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return err
	}
	status, err := windows.WaitForSingleObject(pi.Process, 120000)
	if err != nil {
		return err
	}
	if status != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("wait ended with status %d", status)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("process exit %#x", code)
	}
	return nil
}

func checkToken(process windows.Handle, sid *windows.SID) error {
	var token windows.Token
	if err := windows.OpenProcessToken(process, windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	const tokenAppContainerSid = 31
	var buf [64]uintptr
	var size uint32
	if err := windows.GetTokenInformation(token, tokenAppContainerSid, (*byte)(unsafe.Pointer(&buf[0])), uint32(unsafe.Sizeof(buf)), &size); err != nil {
		return err
	}
	got := *(**windows.SID)(unsafe.Pointer(&buf[0]))
	if got == nil || !sid.Equals(got) {
		return errors.New("unexpected process AppContainer SID")
	}
	return nil
}
