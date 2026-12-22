//go:build windows && windows_second_sid

package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestWindowsSecondSIDCannotOpenPrivateState(t *testing.T) {
	if os.Getenv("ABOARD_TEST_SECOND_SID") != "1" {
		t.Skip("the disposable Windows runner account test requires explicit opt-in")
	}
	if os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("ABOARD_RUNNER_ENVIRONMENT") != "github-hosted" ||
		os.Getenv("RUNNER_OS") != "Windows" {
		t.Fatal("account creation requires a disposable GitHub-hosted Windows runner")
	}
	owner := windows.GetCurrentProcessToken()
	if !owner.IsElevated() {
		t.Fatal("the Windows runner must already have permission to provision a temporary local account")
	}
	user, err := owner.GetTokenUser()
	if err != nil {
		t.Fatal("read the runner identity:", err)
	}

	state := filepath.Join(t.TempDir(), "private state")
	listener, err := Listen(Path(state))
	if err != nil {
		t.Fatal("start the private control listener:", err)
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-closed
	})
	address, err := Identity(Path(state))
	if err != nil {
		t.Fatal("resolve the test control listener:", err)
	}
	stateFile := filepath.Join(state, "fixture")
	if err := os.WriteFile(stateFile, []byte("synthetic state\n"), 0o600); err != nil {
		t.Fatal("create the fixture file:", err)
	}
	checks := []struct {
		kind   string
		target string
		access uint32
	}{
		{"state file", stateFile, windows.GENERIC_READ},
		{"control pipe", address, windows.FILE_GENERIC_READ | windows.FILE_WRITE_DATA},
	}
	for _, check := range checks {
		if err := openAndClose(t.Context(), check.target, check.access); err != nil {
			t.Fatalf("the owner cannot open the test %s: %v", check.kind, err)
		}
	}

	other := temporaryTestAccount(t)
	want, err := other.GetTokenUser()
	if err != nil || want.User.Sid.Equals(user.User.Sid) {
		t.Fatal("the second token must identify a different Windows account")
	}
	// Execute only the two kernel open operations while impersonating. Open an
	// already pinned target name, so path discovery and client-side checks cannot
	// account for a refusal.
	err = withTestToken(other, func() error {
		var current windows.Token
		if err := windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &current); err != nil {
			return fmt.Errorf("read the effective thread token: %w", err)
		}
		defer func() { _ = current.Close() }()
		actual, err := current.GetTokenUser()
		if err != nil || !actual.User.Sid.Equals(want.User.Sid) {
			return errors.New("the probe must execute under the second account's SID")
		}
		admin, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
		if err != nil {
			return fmt.Errorf("resolve the built-in administrators group: %w", err)
		}
		groups, err := current.GetTokenGroups()
		if err != nil {
			return fmt.Errorf("read the second account's group membership: %w", err)
		}
		for _, group := range groups.AllGroups() {
			if group.Sid.Equals(admin) {
				return errors.New("the second account must not belong to administrators")
			}
		}
		authenticated, err := windows.CreateWellKnownSid(windows.WinAuthenticatedUserSid)
		if err != nil {
			return fmt.Errorf("resolve the authenticated users group: %w", err)
		}
		member, err := current.IsMember(authenticated)
		if err != nil || !member || current.IsElevated() {
			return errors.New("the second account must have a standard user token")
		}
		for _, check := range checks {
			if err := openAndClose(t.Context(), check.target, check.access); err == nil {
				return fmt.Errorf("second SID opened the test %s", check.kind)
			} else if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				return fmt.Errorf("second SID open of the test %s returned %w, want access denied", check.kind, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range checks {
		if err := openAndClose(t.Context(), check.target, check.access); err != nil {
			t.Fatalf("the owner lost access to the test %s: %v", check.kind, err)
		}
	}
}

func openAndClose(ctx context.Context, target string, access uint32) error {
	name, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		h, err := windows.CreateFile(name, access, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			return windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_PIPE_BUSY) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-poll.C:
		}
	}
}

// userInfo1 is the Win32 USER_INFO_1 structure accepted by NetUserAdd.
type userInfo1 struct {
	name       *uint16
	password   *uint16
	age        uint32
	privilege  uint32
	home       *uint16
	comment    *uint16
	flags      uint32
	scriptPath *uint16
}

func temporaryTestAccount(t *testing.T) windows.Token {
	t.Helper()
	const (
		userInfoLevel        = 1
		userPrivilege        = 1
		normalAccount        = 0x0200
		scriptFlag           = 0x0001
		logonInteractive     = 2
		logonProviderDefault = 0
	)
	netapi := windows.NewLazySystemDLL("netapi32.dll")
	add, del := netapi.NewProc("NetUserAdd"), netapi.NewProc("NetUserDel")
	logon := windows.NewLazySystemDLL("advapi32.dll").NewProc("LogonUserW")

	var suffix [6]byte
	_, _ = rand.Read(suffix[:])
	name, _ := windows.UTF16PtrFromString("abqa-" + hex.EncodeToString(suffix[:]))
	var entropy [24]byte
	_, _ = rand.Read(entropy[:])
	var encoded [2 * len(entropy)]byte
	hex.Encode(encoded[:], entropy[:])
	clear(entropy[:])
	var password [4 + len(encoded) + 1]uint16
	copy(password[:], []uint16{'A', 'a', '9', '!'})
	for i, b := range encoded {
		password[4+i] = uint16(b)
	}
	clear(encoded[:])
	defer clear(password[:])
	info := userInfo1{name: name, password: &password[0], privilege: userPrivilege, flags: normalAccount | scriptFlag}
	rc, _, _ := add.Call(0, userInfoLevel, uintptr(unsafe.Pointer(&info)), 0) //nolint:gosec // NetUserAdd reads the level 1 structure during the call.
	runtime.KeepAlive(info)
	if rc != 0 {
		t.Fatalf("create the temporary test account: Windows status %d", rc)
	}
	t.Cleanup(func() {
		rc, _, _ := del.Call(0, uintptr(unsafe.Pointer(name))) //nolint:gosec // NetUserDel accepts a UTF-16 pointer.
		if rc != 0 {
			t.Errorf("remove the temporary test account: Windows status %d", rc)
		}
	})

	// Interactive logon gives a local user token. We never load the user's profile
	// or pass credentials to another process.
	domain, _ := windows.UTF16PtrFromString(".")
	var token windows.Token
	//nolint:gosec // LogonUserW takes three UTF-16 pointers and writes the local token.
	ok, _, err := logon.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(domain)),
		uintptr(unsafe.Pointer(&password[0])), logonInteractive, logonProviderDefault, uintptr(unsafe.Pointer(&token)))
	if ok == 0 {
		t.Fatal("log on the temporary test account:", err)
	}
	t.Cleanup(func() { _ = token.Close() })
	return token
}

func withTestToken(token windows.Token, probe func() error) error {
	var impersonation windows.Token
	if err := windows.DuplicateTokenEx(token, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil,
		windows.SecurityImpersonation, windows.TokenImpersonation, &impersonation); err != nil {
		return fmt.Errorf("duplicate the test token: %w", err)
	}
	defer func() { _ = impersonation.Close() }()
	result := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		if err := windows.SetThreadToken(nil, impersonation); err != nil {
			runtime.UnlockOSThread()
			result <- fmt.Errorf("assign the second token to the probe thread: %w", err)
			return
		}
		err := probe()
		if undo := windows.RevertToSelf(); undo != nil {
			// Returning with the thread locked makes Go discard the thread.
			result <- fmt.Errorf("clear the probe thread's test token: %w", undo)
			return
		}
		runtime.UnlockOSThread()
		result <- err
	}()
	return <-result
}
