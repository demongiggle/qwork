package tools

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var userenv = windows.NewLazySystemDLL("userenv.dll")

func createShellProfile(name string) (*windows.SID, func() error, error) {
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

// Set protected ACLs only on empty, freshly created staging directories.
// Host settings and user files are never re-permissioned.
func restrictStage(path, owner, grants string, writable bool) error {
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

// Windows SDK SECURITY_CAPABILITIES. Only the optional runtime read capability is used.
type securityCapabilities struct {
	sid             *windows.SID
	capabilities    *windows.SIDAndAttributes
	count, reserved uint32
}

func runAppContainer(ctx context.Context, dir, executable, command string, env []string, sid, capability *windows.SID, output *shellOutput) (uint32, error) {
	const securityCaps = 0x20009 // PROC_THREAD_ATTRIBUTE_SECURITY_CAPABILITIES
	attrs, err := windows.NewProcThreadAttributeList(2)
	if err != nil {
		return 0, err
	}
	defer attrs.Delete()
	caps := securityCapabilities{sid: sid}
	if capability != nil {
		caps.capabilities = &windows.SIDAndAttributes{Sid: capability, Attributes: windows.SE_GROUP_ENABLED}
		caps.count = 1
	}
	defer runtime.KeepAlive(&caps)
	if err := attrs.Update(securityCaps, unsafe.Pointer(&caps), unsafe.Sizeof(caps)); err != nil {
		return 0, fmt.Errorf("security capabilities: %w", err)
	}

	// Only the anonymous output pipe and NUL may cross the process boundary.
	reader, writer, err := os.Pipe()
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	defer writer.Close()
	null, err := os.Open(os.DevNull)
	if err != nil {
		return 0, err
	}
	defer null.Close()
	handles := [2]windows.Handle{windows.Handle(null.Fd()), windows.Handle(writer.Fd())}
	for _, h := range handles {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return 0, err
		}
	}
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_HANDLE_LIST, unsafe.Pointer(&handles[0]), unsafe.Sizeof(handles)); err != nil {
		return 0, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(job)
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return 0, err
	}

	app, err := windows.UTF16PtrFromString(executable)
	if err != nil {
		return 0, err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	line, err := windows.UTF16PtrFromString(`cmd.exe /d /s /c "` + command + `"`)
	if err != nil {
		return 0, err
	}
	var environment []uint16
	for _, item := range env {
		entry, err := windows.UTF16FromString(item)
		if err != nil {
			return 0, err
		}
		environment = append(environment, entry...)
	}
	environment = append(environment, 0)
	si := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Flags = windows.STARTF_USESTDHANDLES
	si.StdInput, si.StdOutput, si.StdErr = handles[0], handles[1], handles[1]
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	const flags = windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED |
		windows.CREATE_NO_WINDOW | windows.CREATE_UNICODE_ENVIRONMENT
	if err := windows.CreateProcess(app, line, nil, nil, true, flags, &environment[0], cwd, &si.StartupInfo, &pi); err != nil {
		return 0, fmt.Errorf("create isolated process: %w", err)
	}
	defer windows.CloseHandle(pi.Process)
	defer windows.CloseHandle(pi.Thread)
	// No code runs before containment. No retries outside the sandbox.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		windows.TerminateProcess(pi.Process, 1)
		return 0, fmt.Errorf("assign job: %w", err)
	}
	if err := checkShellToken(pi.Process, sid); err != nil {
		return 0, err
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	writer.Close()
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		return 0, err
	}
	drained := make(chan error, 1)
	go func() { _, err := io.Copy(output, reader); drained <- err }()
	// Closing the job kills every remaining descendant. Do not inspect staged
	// output until all processes have exited and the output pipe is drained.
	code, waitErr := waitShell(ctx, pi.Process)
	stopErr := stopShellJob(job)
	if stopErr != nil {
		reader.Close()
	}
	return code, errors.Join(waitErr, stopErr, <-drained)
}

func waitShell(ctx context.Context, process windows.Handle) (uint32, error) {
	for {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		status, err := windows.WaitForSingleObject(process, 50)
		if err != nil {
			return 0, err
		}
		if status == uint32(windows.WAIT_TIMEOUT) {
			continue
		}
		if status != windows.WAIT_OBJECT_0 {
			return 0, fmt.Errorf("unexpected wait status %d", status)
		}
		var code uint32
		err = windows.GetExitCodeProcess(process, &code)
		return code, err
	}
}

func stopShellJob(job windows.Handle) error {
	if err := windows.TerminateJobObject(job, 1); err != nil {
		return err
	}
	// JOBOBJECT_BASIC_ACCOUNTING_INFORMATION from the Windows SDK.
	var info struct {
		Times                                 [4]int64
		PageFaults, Total, Active, Terminated uint32
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)), nil); err != nil {
			return err
		}
		if info.Active == 0 {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New("timed out closing the shell job")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func checkShellToken(process windows.Handle, sid *windows.SID) error {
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
