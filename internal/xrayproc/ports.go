package xrayproc

import (
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/OPAL-vpn/xray-exporter/internal/netutil"
	"github.com/OPAL-vpn/xray-exporter/internal/xraycfg"
)

const (
	readyTimeout      = 10 * time.Second
	readyPollInterval = 100 * time.Millisecond
	dialTimeout       = 100 * time.Millisecond
	// startAttempts bounds the starts of one instance whose ports were taken.
	startAttempts = 3
)

// FreePort reserves and releases a loopback TCP port for xray to bind.
func FreePort() (int, error) {
	ln, err := net.Listen("tcp", netutil.LoopbackHost+":0")
	if err != nil {
		return 0, fmt.Errorf("reserve loopback port: %w", err)
	}
	defer ln.Close()

	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("reserve loopback port: got %T", ln.Addr())
	}
	return addr.Port, nil
}

// freeUDPPort is FreePort for UDP.
func freeUDPPort() (int, error) {
	conn, err := net.ListenPacket("udp", netutil.LoopbackHost+":0")
	if err != nil {
		return 0, fmt.Errorf("reserve loopback udp port: %w", err)
	}
	defer conn.Close()

	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return 0, fmt.Errorf("reserve loopback udp port: got %T", conn.LocalAddr())
	}
	return addr.Port, nil
}

// AllocatePorts reserves the two loopback ports an instance binds: socks on TCP
// and DNS on UDP. TCP and UDP ports are taken independently, so each one is
// reserved with the protocol of its inbound.
func AllocatePorts() (xraycfg.Ports, error) {
	socks, err := FreePort()
	if err != nil {
		return xraycfg.Ports{}, err
	}
	dns, err := freeUDPPort()
	if err != nil {
		return xraycfg.Ports{}, err
	}
	if dns == socks {
		if dns, err = freeUDPPort(); err != nil {
			return xraycfg.Ports{}, err
		}
		if dns == socks {
			return xraycfg.Ports{}, fmt.Errorf("port allocation returned %d twice", socks)
		}
	}
	return xraycfg.Ports{Socks: socks, DNS: dns}, nil
}

// RetryPortTaken calls start again while it fails because a port was taken. A
// reserved port is free until the core binds it, so another socket can get it
// first. start must allocate new ports on every call.
func RetryPortTaken[T any](start func() (T, error)) (T, error) {
	for attempt := 1; ; attempt++ {
		inst, err := start()
		if err == nil || attempt == startAttempts || !portTaken(err) {
			return inst, err
		}
	}
}

// portTaken matches the text because Ferrum reports its errors only as text.
func portTaken(err error) bool {
	return strings.Contains(strings.ToLower(err.Error()), "address already in use")
}

// WaitForSocks returns once the socks inbound on port accepts.
func WaitForSocks(port int) error {
	addr := netutil.LoopbackAddr(port)
	deadline := time.Now().Add(readyTimeout)
	for {
		conn, err := net.DialTimeout("tcp", addr, dialTimeout)
		if err == nil {
			conn.Close()
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("socks inbound on %s not accepting after %s: %w", addr, readyTimeout, err)
		}
		time.Sleep(readyPollInterval)
	}
}
