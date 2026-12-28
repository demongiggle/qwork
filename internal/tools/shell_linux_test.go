//go:build linux

package tools

import (
	"encoding/binary"
	"io"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"
)

func evalSeccompBPF(t *testing.T, prog []unix.SockFilter, arch, nr uint32, arg0 uint64) uint32 {
	t.Helper()
	var data [64]byte
	binary.NativeEndian.PutUint32(data[0:4], nr)
	binary.NativeEndian.PutUint32(data[4:8], arch)
	binary.NativeEndian.PutUint64(data[16:24], arg0)

	var acc uint32
	for pc := 0; pc < len(prog); {
		ins := prog[pc]
		switch ins.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			acc = binary.NativeEndian.Uint32(data[ins.K : ins.K+4])
			pc++
		case unix.BPF_ALU | unix.BPF_AND | unix.BPF_K:
			acc &= ins.K
			pc++
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			if acc == ins.K {
				pc += 1 + int(ins.Jt)
			} else {
				pc += 1 + int(ins.Jf)
			}
		case unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			if acc&ins.K != 0 {
				pc += 1 + int(ins.Jt)
			} else {
				pc += 1 + int(ins.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return ins.K
		default:
			t.Fatalf("unexpected BPF opcode %#x at pc=%d", ins.Code, pc)
		}
	}
	t.Fatal("BPF program fell off end")
	return 0
}

func TestShellFilterBPF(t *testing.T) {
	arch := map[string]uint32{"amd64": unix.AUDIT_ARCH_X86_64, "arm64": unix.AUDIT_ARCH_AARCH64}[runtime.GOARCH]
	if arch == 0 {
		t.Skipf("unsupported arch %s", runtime.GOARCH)
	}
	f, err := shellFilter()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	var prog []unix.SockFilter
	for off := 0; off < len(raw); off += 8 {
		var ins unix.SockFilter
		if _, err := binary.Decode(raw[off:off+8], binary.NativeEndian, &ins); err != nil {
			t.Fatal(err)
		}
		prog = append(prog, ins)
	}

	const (
		allow  = uint32(unix.SECCOMP_RET_ALLOW)
		eperm  = uint32(unix.SECCOMP_RET_ERRNO) | uint32(unix.EPERM)
		enosys = uint32(unix.SECCOMP_RET_ERRNO) | uint32(unix.ENOSYS)
	)
	threadFlags := uint64(unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_THREAD)
	for _, tc := range []struct {
		name string
		arch uint32
		nr   uint32
		arg0 uint64
		want uint32
	}{
		{"wrong arch", unix.AUDIT_ARCH_I386, unix.SYS_READ, 0, eperm},
		{"socket", arch, unix.SYS_SOCKET, 0, eperm},
		{"socket x32", arch, unix.SYS_SOCKET | 0x40000000, 0, eperm},
		{"io_uring_setup", arch, unix.SYS_IO_URING_SETUP, 0, eperm},
		{"unshare", arch, unix.SYS_UNSHARE, unix.CLONE_NEWUSER, eperm},
		{"clone3", arch, unix.SYS_CLONE3, 0, enosys},
		{"clone userns", arch, unix.SYS_CLONE, unix.CLONE_NEWUSER | uint64(unix.SIGCHLD), eperm},
		{"clone thread", arch, unix.SYS_CLONE, threadFlags, allow},
		{"socketpair", arch, unix.SYS_SOCKETPAIR, 0, allow},
		{"read", arch, unix.SYS_READ, 0, allow},
	} {
		if got := evalSeccompBPF(t, prog, tc.arch, tc.nr, tc.arg0); got != tc.want {
			t.Errorf("%s: got %#x, want %#x", tc.name, got, tc.want)
		}
	}
}
