package tools

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var runtimeGrantMu sync.Mutex

// Give unrelated, disposable AppContainer profiles one common capability
// scoped to this runtime directory. Persist just the inheritable RX entry.
func runtimeCapability(ctx context.Context, dist string) (*windows.SID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.Contains(dist, ";") {
		return nil, errors.New("portable runtime path cannot contain a PATH separator")
	}
	runtimeGrantMu.Lock()
	defer runtimeGrantMu.Unlock()
	path, err := windows.UTF16PtrFromString(dist)
	if err != nil {
		return nil, err
	}
	// Hold the directory open without delete sharing through the ACL update.
	h, err := windows.CreateFile(path, windows.READ_CONTROL|windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return nil, err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_DIRECTORY {
		return nil, errors.New("expected a standalone runtime directory")
	}
	// Custom application capability SID, distinct from published Windows capabilities.
	key := fmt.Sprintf("QWork.Python.%x.%x.%x.%s", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, strings.ToUpper(dist))
	hash := sha256.Sum256([]byte(key))
	name := "S-1-15-3-1024"
	for i := 0; i < len(hash); i += 4 {
		name += fmt.Sprintf("-%d", binary.LittleEndian.Uint32(hash[i:]))
	}
	sid, err := windows.StringToSid(name)
	if err != nil {
		return nil, err
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return nil, err
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil {
		return nil, errors.New("portable runtime requires a directory ACL")
	}
	const rx = windows.FILE_GENERIC_READ | windows.FILE_GENERIC_EXECUTE
	const inherit = windows.SUB_CONTAINERS_AND_OBJECTS_INHERIT
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, i, &ace); err != nil {
			return nil, err
		}
		if ace.Header.AceType == windows.ACCESS_ALLOWED_ACE_TYPE && (*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(sid) {
			if ace.Mask != rx || ace.Header.AceFlags != inherit {
				return nil, errors.New("unexpected runtime capability permissions")
			}
			return sid, nil
		}
	}
	// Check the trusted runtime before Windows propagates permissions to its descendants.
	root, err := os.OpenRoot(dist)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	err = walkShellTree(ctx, root, func(name string, dir bool) error {
		if dir {
			return nil
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		defer file.Close()
		return checkStageFile(file)
	})
	if err != nil {
		return nil, err
	}
	updated, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: rx, AccessMode: windows.GRANT_ACCESS, Inheritance: inherit,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_GROUP, TrusteeValue: windows.TrusteeValueFromSID(sid)},
	}}, acl)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := windows.SetNamedSecurityInfo(dist, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, updated, nil); err != nil {
		return nil, fmt.Errorf("grant read and execute on %s: %w", dist, err)
	}
	return sid, nil
}

// A junction gives scripts the same ../qwork/bin layout as Bubblewrap.
// The target retains its own ACL. The shell cannot replace the junction.
func linkPortableBin(link, target string) error {
	if !filepath.IsAbs(target) || len(filepath.VolumeName(target)) != 2 {
		return errors.New("portable bin requires a local drive")
	}
	if err := os.Mkdir(link, 0700); err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)

	// REPARSE_DATA_BUFFER with a MountPointReparseBuffer payload. Offsets
	// and lengths are in bytes, excluding the two UTF-16 terminators.
	substitute, err := windows.UTF16FromString(`\??\` + target)
	if err != nil {
		return err
	}
	printName := substitute[4:]
	size := 16 + 2*(len(substitute)+len(printName))
	if size > windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE {
		return windows.ERROR_FILENAME_EXCED_RANGE
	}
	buf := make([]byte, 0, size)
	buf = binary.LittleEndian.AppendUint32(buf, windows.IO_REPARSE_TAG_MOUNT_POINT)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(size-8))
	buf = binary.LittleEndian.AppendUint16(buf, 0)
	buf = binary.LittleEndian.AppendUint16(buf, 0)
	buf = binary.LittleEndian.AppendUint16(buf, uint16(2*len(substitute)-2))
	buf = binary.LittleEndian.AppendUint16(buf, uint16(2*len(substitute)))
	buf = binary.LittleEndian.AppendUint16(buf, uint16(2*len(printName)-2))
	for _, name := range [][]uint16{substitute, printName} {
		for _, unit := range name {
			buf = binary.LittleEndian.AppendUint16(buf, unit)
		}
	}
	var returned uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &returned, nil)
}
