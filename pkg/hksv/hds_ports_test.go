package hksv

import (
	"net"
	"testing"
)

func TestHDSPorts(t *testing.T) {
	loopback := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}
	first, err := net.ListenTCP("tcp", loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := net.ListenTCP("tcp", loopback)
	if err != nil {
		t.Fatal(err)
	}
	secondPort := uint16(second.Addr().(*net.TCPAddr).Port)
	second.Close()

	s := Server{hdsPorts: []uint16{uint16(first.Addr().(*net.TCPAddr).Port)}}
	if l, err := s.listenHDS(loopback); err == nil {
		l.Close()
		t.Fatal("configured ports exhausted; must not choose arbitrary port")
	}
	s.hdsPorts = append(s.hdsPorts, secondPort)
	l, err := s.listenHDS(loopback)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addr := l.Addr().(*net.TCPAddr)
	if addr.Port != int(secondPort) || !addr.IP.Equal(loopback.IP) {
		t.Fatalf("unexpected HDS listener: %v", addr)
	}
	if _, err := NewServer(Config{HDSPorts: []uint16{0}}); err == nil {
		t.Fatal("zero must not silently request an arbitrary port")
	}
}
