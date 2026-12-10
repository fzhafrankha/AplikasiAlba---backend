package mailer

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func selfSigned(t *testing.T) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses: []net.IP{net.ParseIP("127.0.0.1")}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// fakeSMTP speaks just enough SMTP for one delivery. It records whether AUTH arrived over TLS.
type fakeSMTP struct {
	ln        net.Listener
	starttls  bool
	authOnTLS chan bool
	data      chan string
}

func startFake(t *testing.T, offerTLS bool) *fakeSMTP {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln, starttls: offerTLS, authOnTLS: make(chan bool, 1), data: make(chan string, 1)}
	cert := selfSigned(t)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		isTLS := false
		rw := bufio.NewReadWriter(bufio.NewReader(conn), bufio.NewWriter(conn))
		say := func(s string) { _, _ = rw.WriteString(s + "\r\n"); _ = rw.Flush() }
		say("220 fake ESMTP")
		for {
			line, err := rw.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"):
				if f.starttls && !isTLS {
					say("250-fake\r\n250 STARTTLS")
				} else {
					say("250-fake\r\n250 AUTH PLAIN")
				}
			case cmd == "STARTTLS":
				say("220 go ahead")
				tc := tls.Server(conn, &tls.Config{Certificates: []tls.Certificate{cert}})
				if err := tc.Handshake(); err != nil {
					return
				}
				isTLS = true
				rw = bufio.NewReadWriter(bufio.NewReader(tc), bufio.NewWriter(tc))
			case strings.HasPrefix(cmd, "AUTH"):
				f.authOnTLS <- isTLS
				say("235 ok")
			case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				say("250 ok")
			case cmd == "DATA":
				say("354 send")
				var sb strings.Builder
				for {
					l, err := rw.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					sb.WriteString(l)
				}
				f.data <- sb.String()
				say("250 queued")
			case cmd == "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func newTestMailer(t *testing.T, f *fakeSMTP) *SMTP {
	host, port, _ := net.SplitHostPort(f.ln.Addr().String())
	m, err := NewSMTP(host, port, "trevora@gmail.com", "app-password", "Trevora <trevora@gmail.com>")
	if err != nil {
		t.Fatal(err)
	}
	m.tlsConfig = &tls.Config{InsecureSkipVerify: true} // self-signed test cert
	return m
}

func TestSMTPSendsOverSTARTTLS(t *testing.T) {
	f := startFake(t, true)
	m := newTestMailer(t, f)
	err := m.Send(context.Background(), Message{To: "siti@example.com", Subject: "Kode verifikasi Trevora", Text: "Kode: 123456", HTML: "<b>123456</b>"})
	if err != nil {
		t.Fatal(err)
	}
	if !<-f.authOnTLS {
		t.Fatal("AUTH was sent before TLS")
	}
	body := <-f.data
	for _, want := range []string{"From: \"Trevora\" <trevora@gmail.com>", "To: <siti@example.com>", "multipart/alternative", "text/plain; charset=utf-8", "123456", "Message-ID: <"} {
		if !strings.Contains(body, want) {
			t.Errorf("message missing %q:\n%s", want, body)
		}
	}
}

func TestSMTPRefusesServerWithoutSTARTTLS(t *testing.T) {
	f := startFake(t, false)
	m := newTestMailer(t, f)
	err := m.Send(context.Background(), Message{To: "siti@example.com", Subject: "x", Text: "y"})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("expected STARTTLS refusal, got %v", err)
	}
	select {
	case <-f.authOnTLS:
		t.Fatal("credentials sent to a server without TLS")
	default:
	}
}
