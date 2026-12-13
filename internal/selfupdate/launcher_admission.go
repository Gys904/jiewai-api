package selfupdate

import (
	"bufio"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"time"
)

const (
	admissionAddressEnv = "JIEWAI_SELF_UPDATE_ADMISSION_ADDR"
	admissionNonceEnv   = "JIEWAI_SELF_UPDATE_ADMISSION_NONCE"
	bootIdentityEnv     = "JIEWAI_SELF_UPDATE_BOOT_ID"
	readOnlyStartupEnv  = "JIEWAI_SELF_UPDATE_READ_ONLY"

	admissionProbe     = '?'
	admissionAlive     = '!'
	admissionPermit    = 'A'
	admissionReceived  = 'R'
	admissionInstaller = 'I'
	admissionInterval  = 200 * time.Millisecond
)

var installerAdmitted atomic.Bool

// ControlledStartup reports whether a private launcher admission is required.
// Partial configurations are errors in WaitForAdmission, not standalone boots.
func ControlledStartup() bool {
	return os.Getenv(admissionAddressEnv) != "" || os.Getenv(admissionNonceEnv) != "" || os.Getenv(bootIdentityEnv) != "" || ReadOnlyStartup()
}

// ReadOnlyStartup is set for a candidate or a retained/recovery boot, which
// must check the existing databases without migrating or starting write jobs.
func ReadOnlyStartup() bool { return os.Getenv(readOnlyStartupEnv) == "1" }

// WaitForAdmission reports a fully initialized app and its bound TCP port on
// the launcher's private channel. Do not serve the listener or start any write
// jobs before this returns successfully. It is a no-op for standalone apps.
func WaitForAdmission(ctx context.Context, info BuildInfo, port int) error {
	if !ControlledStartup() {
		return nil
	}
	installerAdmitted.Store(false)
	address, nonce, boot := os.Getenv(admissionAddressEnv), os.Getenv(admissionNonceEnv), os.Getenv(bootIdentityEnv)
	host, controlPort, addressErr := net.SplitHostPort(address)
	controlPortNumber, portErr := strconv.Atoi(controlPort)
	if addressErr != nil || portErr != nil || host != "127.0.0.1" || !validPort(controlPortNumber) ||
		!validIdentity(nonce) || !validIdentity(boot) || !ValidVersion(info.Version) || info.Compatibility != Compatibility || !validPort(port) {
		return errors.New("invalid launcher admission configuration or build info")
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp4", address)
	if err != nil {
		return fmt.Errorf("connect to launcher admission: %w", err)
	}
	defer conn.Close()
	// DialContext only covers the dial, not the subsequent exchange.
	defer closeOnCancel(ctx, conn)()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		return err
	}
	if err := json.NewEncoder(conn).Encode(admissionHello{BuildInfo: info, Port: port, Nonce: nonce, BootID: boot}); err != nil {
		return fmt.Errorf("send launcher readiness: %w", err)
	}
	commands := bufio.NewReader(conn)
	command, err := commands.ReadByte()
	if err != nil || command != admissionProbe {
		return fmt.Errorf("launcher did not check readiness: %w", protocolError(err))
	}
	if err := sendAdmissionByte(conn, admissionAlive); err != nil {
		return err
	}
	command, err = commands.ReadByte()
	if err != nil || command != admissionPermit {
		return fmt.Errorf("launcher did not admit this boot: %w", protocolError(err))
	}

	// Traffic admission is irrevocable. A lost receipt or an uncertain journal
	// publication can only disable future installs, not retract this permit.
	if sendAdmissionByte(conn, admissionReceived) == nil {
		command, err = commands.ReadByte()
		installerAdmitted.Store(err == nil && command == admissionInstaller)
	}
	if !installerAdmitted.Load() {
		_ = os.Setenv(ModeEnv, "0")
	}
	// Keep the boot identity for journal ownership but do not pass the
	// one-use admission secret or address to future subprocesses.
	_ = os.Setenv(admissionNonceEnv, "")
	_ = os.Setenv(admissionAddressEnv, "")
	return nil
}

type startupControl struct {
	address, nonce, bootID string
	readOnly               bool
}

type admissionHello struct {
	BuildInfo
	Port   int    `json:"port"`
	Nonce  string `json:"nonce"`
	BootID string `json:"boot_id"`
}

func listenForAdmission(readOnly bool) (*net.TCPListener, startupControl, error) {
	id, err := newIdentity()
	if err != nil {
		return nil, startupControl{}, err
	}
	nonce, err := newIdentity()
	if err != nil {
		return nil, startupControl{}, err
	}
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		return nil, startupControl{}, err
	}
	return listener, startupControl{address: listener.Addr().String(), nonce: nonce, bootID: id, readOnly: readOnly}, nil
}

func awaitReady(ctx context.Context, listener *net.TCPListener, child *childProcess, control startupControl, expected BuildInfo) (*net.TCPConn, *bufio.Reader, error) {
	deadline, _ := ctx.Deadline()
	for {
		if err := child.startupError(ctx); err != nil {
			return nil, nil, err
		}
		if err := listener.SetDeadline(earliest(deadline, time.Now().Add(admissionInterval))); err != nil {
			return nil, nil, err
		}
		conn, err := listener.AcceptTCP()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				continue
			}
			return nil, nil, err
		}
		if err := conn.SetDeadline(earliest(deadline, time.Now().Add(admissionInterval))); err != nil {
			conn.Close()
			return nil, nil, err
		}
		reader := bufio.NewReaderSize(conn, maxInfoSize+1)
		var hello admissionHello
		data, err := reader.ReadSlice('\n')
		if err != nil || len(data) > maxInfoSize || json.Unmarshal(data, &hello) != nil ||
			subtle.ConstantTimeCompare([]byte(hello.Nonce), []byte(control.nonce)) != 1 {
			conn.Close()
			continue
		}
		if hello.BootID != control.bootID || hello.BuildInfo != expected || !validPort(hello.Port) {
			conn.Close()
			return nil, nil, errors.New("readiness does not match the inspected build, boot or a valid TCP port")
		}
		if err := conn.SetDeadline(deadline); err != nil {
			conn.Close()
			return nil, nil, err
		}
		return conn, reader, nil
	}
}

func closeOnCancel(ctx context.Context, connection io.Closer) func() {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = connection.Close()
		case <-done:
		}
	}()
	return func() { close(done) }
}

func validPort(port int) bool { return port > 0 && port <= 65535 }

func earliest(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func sendAdmissionByte(writer io.Writer, value byte) error {
	n, err := writer.Write([]byte{value})
	if err == nil && n != 1 {
		err = io.ErrShortWrite
	}
	return err
}

func protocolError(err error) error {
	if err != nil {
		return err
	}
	return errors.New("unexpected admission message")
}
