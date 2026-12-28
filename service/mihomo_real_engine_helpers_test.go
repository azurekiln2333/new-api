//go:build mihomo_real_engine

package service

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

// Real-kernel helpers, owned by p4V. The tests live in
// mihomo_real_engine_test.go and the untagged probe in mihomo_process_test.go.

// runMihomoCheck runs `mihomo -t -d workDir -f configPath` and returns the
// combined output. The binary is the upstream release CI verified by SHA-256.
func runMihomoCheck(ctx context.Context, binary, workDir, configPath string) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(callCtx, binary, "-t", "-d", workDir, "-f", configPath).CombinedOutput()
	return string(output), err
}

type configRejectedError struct {
	status int
	detail string
}

func (failure *configRejectedError) Error() string {
	return "controller rejected config with status " + strconv.Itoa(failure.status) + ": " + failure.detail
}

// putMihomoConfig sends a config payload to the controller the way the
// product's sync does: PUT /configs?force=true with a JSON body holding one
// `payload` string.
func putMihomoConfig(ctx context.Context, controller, secret string, payload []byte) error {
	body, err := common.Marshal(struct {
		Payload string `json:"payload"`
	}{Payload: string(payload)})
	if err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(callCtx, http.MethodPut, "http://"+controller+"/configs?force=true", bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+secret)
	request.Header.Set("Content-Type", "application/json")
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 30 * time.Second}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	detail, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	_ = response.Body.Close()
	if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusOK {
		return &configRejectedError{status: response.StatusCode, detail: string(detail)}
	}
	return nil
}

// localSocks5Origin starts a local socks5 server that answers any connect with
// a fixed HTTP marker. It stands in for the upstream node: the socks5 listener
// the kernel installs forwards the probe through this origin, so nothing leaves
// loopback. The server accepts the kernel's username/password handshake.
func localSocks5Origin(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			connection, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go serveSocks5Origin(connection)
		}
	}()
	return listener.Addr().String()
}

func serveSocks5Origin(connection net.Conn) {
	defer connection.Close()
	if _, ok := acceptSocks5Connect(connection); !ok {
		return
	}
	// The tunnelled bytes are the HTTP request the kernel forwards.
	if _, err := io.ReadFull(connection, make([]byte, 4)); err != nil {
		return
	}
	_, _ = connection.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 16\r\nConnection: close\r\n\r\nmihomo-real-probe"))
}

// acceptSocks5Connect answers the username/password handshake and one CONNECT,
// and returns the requested address.
func acceptSocks5Connect(connection net.Conn) (string, bool) {
	_ = connection.SetDeadline(time.Now().Add(10 * time.Second))
	read := func(size int) []byte {
		buffer := make([]byte, size)
		if _, err := io.ReadFull(connection, buffer); err != nil {
			return nil
		}
		return buffer
	}
	readSized := func() []byte {
		length := read(1)
		if length == nil {
			return nil
		}
		return read(int(length[0]))
	}
	header := read(2)
	if header == nil || read(int(header[1])) == nil {
		return "", false
	}
	if _, err := connection.Write([]byte{5, 2}); err != nil {
		return "", false
	}
	if read(1) == nil || readSized() == nil || readSized() == nil {
		return "", false
	}
	if _, err := connection.Write([]byte{1, 0}); err != nil {
		return "", false
	}
	request := read(4)
	if request == nil {
		return "", false
	}
	host := ""
	switch request[3] {
	case 1:
		host = net.IP(read(4)).String()
	case 3:
		host = string(readSized())
	case 4:
		host = net.IP(read(16)).String()
	}
	port := read(2)
	if port == nil {
		return "", false
	}
	// Success, bound address 0.0.0.0:0.
	if _, err := connection.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
		return "", false
	}
	return net.JoinHostPort(host, strconv.Itoa(int(binary.BigEndian.Uint16(port)))), true
}

// localSocks5Relay is a front node: it forwards to the requested loopback
// address and counts how often each address was asked for.
func localSocks5Relay(t *testing.T) (string, func(address string) int) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	var mu sync.Mutex
	counts := map[string]int{}
	go func() {
		for {
			connection, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			go func() {
				defer connection.Close()
				address, ok := acceptSocks5Connect(connection)
				if !ok {
					return
				}
				mu.Lock()
				counts[address]++
				mu.Unlock()
				host, _, _ := net.SplitHostPort(address)
				if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
					return
				}
				upstream, dialErr := net.DialTimeout("tcp", address, 5*time.Second)
				if dialErr != nil {
					return
				}
				defer upstream.Close()
				go func() { _, _ = io.Copy(upstream, connection) }()
				_, _ = io.Copy(connection, upstream)
			}()
		}
	}()
	return listener.Addr().String(), func(address string) int {
		mu.Lock()
		defer mu.Unlock()
		return counts[address]
	}
}

// freeLoopbackPort reserves and releases a loopback port for a listener the
// test asks the kernel to open.
func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	return port
}

// socks5HTTPGet opens an authenticated socks5 connection to the listener the
// kernel runs, asks it to connect to the origin, and returns the HTTP body the
// origin sends back. The listener's authentication is part of the proof: the
// generated credential must be accepted.
func socks5HTTPGet(t *testing.T, proxyHost string, proxyPort int, username, password, originHost string, originPort int) string {
	t.Helper()
	connection, err := net.DialTimeout("tcp", net.JoinHostPort(proxyHost, strconv.Itoa(proxyPort)), 5*time.Second)
	require.NoError(t, err)
	defer connection.Close()
	require.NoError(t, connection.SetDeadline(time.Now().Add(10*time.Second)))

	_, err = connection.Write([]byte{5, 1, 2})
	require.NoError(t, err)
	reply := make([]byte, 2)
	_, err = io.ReadFull(connection, reply)
	require.NoError(t, err)
	require.Equal(t, []byte{5, 2}, reply, "the listener must require username/password auth")

	auth := append([]byte{1, byte(len(username))}, username...)
	auth = append(auth, byte(len(password)))
	auth = append(auth, password...)
	_, err = connection.Write(auth)
	require.NoError(t, err)
	_, err = io.ReadFull(connection, reply)
	require.NoError(t, err)
	require.Equal(t, []byte{1, 0}, reply, "the listener must accept the generated credential")

	// CONNECT to the origin through the kernel's listener and node chain.
	connect := []byte{5, 1, 0, 1, 127, 0, 0, 1}
	connect = binary.BigEndian.AppendUint16(connect, uint16(originPort))
	_, err = connection.Write(connect)
	require.NoError(t, err)
	head := make([]byte, 4)
	_, err = io.ReadFull(connection, head)
	require.NoError(t, err)
	require.Equal(t, byte(0), head[1], "the kernel must connect to the origin through its socks5 node")
	switch head[3] {
	case 1:
		_, err = io.ReadFull(connection, make([]byte, 4+2))
	case 3:
		domainLength := make([]byte, 1)
		_, err = io.ReadFull(connection, domainLength)
		if err == nil {
			_, err = io.ReadFull(connection, make([]byte, int(domainLength[0])+2))
		}
	case 4:
		_, err = io.ReadFull(connection, make([]byte, 16+2))
	}
	require.NoError(t, err)

	request := "GET /probe HTTP/1.1\r\nHost: " + net.JoinHostPort(originHost, strconv.Itoa(originPort)) + "\r\nConnection: close\r\n\r\n"
	_, err = connection.Write([]byte(request))
	require.NoError(t, err)
	response, err := io.ReadAll(io.LimitReader(connection, 64<<10))
	require.NoError(t, err)
	_, after, found := bytes.Cut(response, []byte("\r\n\r\n"))
	require.True(t, found, "the origin must answer with an HTTP response")
	return string(after)
}
