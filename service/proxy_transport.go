package service

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/model"
)

type managedListenerTransport struct {
	transport *http.Transport
	proxy     model.Proxy
}

func (transport *managedListenerTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request == nil || model.ReadyManagedProxy(request.Context(), &transport.proxy) != nil {
		return nil, ErrManagedProxyUnavailable
	}
	return transport.transport.RoundTrip(request)
}

func (transport *managedListenerTransport) CloseIdleConnections() {
	transport.transport.CloseIdleConnections()
}

// Dial authenticates on the same connection that carries CONNECT. A permissive
// SOCKS dialer which offers no-auth would undo the sync credential fence.
func (transport *managedListenerTransport) dial(ctx context.Context, network, address string) (net.Conn, error) {
	if model.ReadyManagedProxy(ctx, &transport.proxy) != nil {
		return nil, ErrManagedProxyUnavailable
	}
	host, portText, err := net.SplitHostPort(address)
	port, portErr := strconv.Atoi(portText)
	if err != nil || portErr != nil || port < 1 || port > 65535 || len(host) == 0 || len(host) > 255 {
		return nil, ErrManagedProxyUnavailable
	}
	username, err := transport.proxy.OpenUsername()
	if err != nil || len(username) == 0 || len(username) > 255 {
		clear(username)
		return nil, ErrManagedProxyUnavailable
	}
	defer clear(username)
	password, err := transport.proxy.OpenPassword()
	if err != nil || len(password) == 0 || len(password) > 255 {
		clear(password)
		return nil, ErrManagedProxyUnavailable
	}
	defer clear(password)
	callContext, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	connection, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(callContext, "tcp", net.JoinHostPort(transport.proxy.Host, strconv.Itoa(transport.proxy.Port)))
	if err != nil {
		return nil, ErrManagedProxyUnavailable
	}
	success := false
	defer func() {
		if !success {
			_ = connection.Close()
		}
	}()
	stopped := make(chan struct{})
	stop := context.AfterFunc(callContext, func() { _ = connection.Close(); close(stopped) })
	listenerStopped := false
	defer func() {
		if !listenerStopped && !stop() {
			<-stopped
		}
	}()
	deadline, _ := callContext.Deadline()
	if connection.SetDeadline(deadline) != nil {
		return nil, ErrManagedProxyUnavailable
	}
	if n, err := connection.Write([]byte{5, 1, 2}); err != nil || n != 3 {
		return nil, ErrManagedProxyUnavailable
	}
	var reply [2]byte
	if _, err := io.ReadFull(connection, reply[:]); err != nil || reply != [2]byte{5, 2} {
		return nil, ErrManagedProxyUnavailable
	}
	auth := append([]byte{1, byte(len(username))}, username...)
	auth = append(auth, byte(len(password)))
	auth = append(auth, password...)
	defer clear(auth)
	if n, err := connection.Write(auth); err != nil || n != len(auth) {
		return nil, ErrManagedProxyUnavailable
	}
	if _, err := io.ReadFull(connection, reply[:]); err != nil || reply != [2]byte{1, 0} {
		return nil, ErrManagedProxyUnavailable
	}
	command := []byte{5, 1, 0}
	if ip := net.ParseIP(host); ip != nil {
		if ipv4 := ip.To4(); ipv4 != nil {
			command = append(command, 1)
			command = append(command, ipv4...)
		} else {
			command = append(command, 4)
			command = append(command, ip.To16()...)
		}
	} else {
		command = append(command, 3, byte(len(host)))
		command = append(command, host...)
	}
	command = binary.BigEndian.AppendUint16(command, uint16(port))
	if n, err := connection.Write(command); err != nil || n != len(command) {
		return nil, ErrManagedProxyUnavailable
	}
	var response [4]byte
	if _, err := io.ReadFull(connection, response[:]); err != nil || response[0] != 5 || response[1] != 0 || response[2] != 0 {
		return nil, ErrManagedProxyUnavailable
	}
	length := 0
	switch response[3] {
	case 1:
		length = 4
	case 4:
		length = 16
	case 3:
		var size [1]byte
		if _, err := io.ReadFull(connection, size[:]); err != nil {
			return nil, ErrManagedProxyUnavailable
		}
		length = int(size[0])
	default:
		return nil, ErrManagedProxyUnavailable
	}
	if _, err := io.CopyN(io.Discard, connection, int64(length+2)); err != nil {
		return nil, ErrManagedProxyUnavailable
	}
	if callContext.Err() != nil || model.ReadyManagedProxy(ctx, &transport.proxy) != nil {
		return nil, ErrManagedProxyUnavailable
	}
	listenerStopped = true
	if !stop() {
		<-stopped
		return nil, ErrManagedProxyUnavailable
	}
	if connection.SetDeadline(time.Time{}) != nil {
		return nil, ErrManagedProxyUnavailable
	}
	success = true
	return connection, nil
}
