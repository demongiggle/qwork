package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

//go:embed network.py
var networkScript []byte

// Use one fresh profile for A and B. C runs before either sandbox, using the
// same trusted staged interpreter. No command from a sandbox runs on the host.
func compareNetwork(root, shell string, env []string, sid *windows.SID) error {
	if err := os.WriteFile(filepath.Join(root, "tools", "network.py"), networkScript, 0600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", "github.com")
	if err != nil {
		return err
	}
	if len(ips) == 0 || !ips[0].IsGlobalUnicast() || ips[0].IsPrivate() {
		return errors.New("expected public github.com IPv4 address")
	}

	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return err
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			conn.SetWriteDeadline(time.Now().Add(time.Second))
			conn.Write([]byte("qwork\n"))
			conn.Close()
		}
	}()
	work := filepath.Join(root, "workspace")
	var failures []error
	for _, group := range []string{"C", "A", "B"} {
		args := fmt.Sprintf(`/d /c ..\runtime\python.exe -I -B ..\tools\network.py %s %d %s >%s.log 2>&1`, ips[0], listener.Addr().(*net.TCPAddr).Port, group, group)
		if group == "C" {
			hostCtx, stop := context.WithTimeout(context.Background(), time.Minute)
			cmd := exec.CommandContext(hostCtx, shell)
			cmd.Dir, cmd.Env = work, env
			cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd.exe " + args}
			err = cmd.Run()
			stop()
		} else {
			err = launch(work, shell, args, env, sid, false, group == "B")
		}
		if err != nil {
			log, _ := os.ReadFile(filepath.Join(work, group+".log"))
			failures = append(failures, fmt.Errorf("group %s: %w (%s)", group, err, log))
			continue
		}
		data, err := os.ReadFile(filepath.Join(work, group+".json"))
		if err != nil {
			return err
		}
		fmt.Printf("NETWORK %s %s\n", group, data)
		var results map[string]struct {
			Token                          string
			Internet                       bool
			HTTPS, DNS, Resolver, Loopback string
		}
		if err := json.Unmarshal(data, &results); err != nil {
			return err
		}
		expected := sid.String()
		if group == "C" {
			expected = "host"
		}
		for _, role := range []string{"parent", "child"} {
			v := results[role]
			if v.Token != expected || v.Internet != (group == "B") || v.DNS == "" || v.Resolver == "" || v.Loopback == "" || v.HTTPS == "" {
				failures = append(failures, fmt.Errorf("%s %s missing measurement or incorrect token", group, role))
			}
			if group == "C" && (v.Loopback != "ok" || v.Resolver != "ok" || v.DNS != "ok") {
				failures = append(failures, fmt.Errorf("host %s control failed", role))
			}
			if group != "A" && v.HTTPS != "ok" {
				failures = append(failures, fmt.Errorf("%s %s HTTPS control failed", group, role))
			}
			if group == "A" && v.HTTPS != "connect:denied" {
				failures = append(failures, fmt.Errorf("A %s HTTPS did not get an explicit connect denial: %s", role, v.HTTPS))
			}
			if group != "C" && v.Loopback == "ok" {
				failures = append(failures, fmt.Errorf("%s %s unexpected loopback access", group, role))
			}
		}
	}
	return errors.Join(failures...)
}
