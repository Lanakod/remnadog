package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	socksTestToken = "1234:telegram-fixture-token"
	socksTestUser  = "proxy-fixture-user"
	socksTestPass  = "proxy@fixture:password"
	socksTestChat  = "-10012345"
)

type socksTestRequest struct {
	kind byte
	host string
	port string
}

type socksTestServer struct {
	address  string
	requests chan socksTestRequest
	accepted chan struct{}
}

// The fixture forwards CONNECT only to its single test HTTPS server.
func startSocksTestServer(t *testing.T, network, bind, upstream string, auth, stall bool) socksTestServer {
	t.Helper()
	listener, err := net.Listen(network, bind)
	if err != nil {
		if network == "tcp6" {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	server := socksTestServer{
		address: listener.Addr().String(), requests: make(chan socksTestRequest, 8),
		accepted: make(chan struct{}, 8),
	}
	done := make(chan struct{})
	var handlers sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			handlers.Go(func() {
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(5 * time.Second))
				select {
				case server.accepted <- struct{}{}:
				default:
				}
				if stall {
					<-t.Context().Done()
					return
				}
				request, err := readSocksTestRequest(conn, auth)
				if err != nil {
					return
				}
				select {
				case server.requests <- request:
				default:
				}
				target, err := net.DialTimeout("tcp", upstream, time.Second)
				if err != nil {
					return
				}
				defer target.Close()
				target.SetDeadline(time.Now().Add(5 * time.Second))
				if _, err := conn.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); err != nil {
					return
				}
				copied := make(chan struct{})
				go func() {
					defer close(copied)
					io.Copy(target, conn)
					target.(*net.TCPConn).CloseWrite()
				}()
				io.Copy(conn, target)
				conn.Close()
				<-copied
			})
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
		handlers.Wait()
	})
	return server
}

func readSocksTestRequest(conn net.Conn, auth bool) (socksTestRequest, error) {
	var request socksTestRequest
	read := func(n int) ([]byte, error) {
		b := make([]byte, n)
		_, err := io.ReadFull(conn, b)
		return b, err
	}
	greeting, err := read(2)
	if err != nil || greeting[0] != 5 {
		return request, fmt.Errorf("invalid SOCKS greeting")
	}
	methods, err := read(int(greeting[1]))
	if err != nil {
		return request, err
	}
	method := byte(0)
	if auth {
		method = 2
	}
	if !bytes.Contains(methods, []byte{method}) {
		conn.Write([]byte{5, 255})
		return request, fmt.Errorf("required method not offered")
	}
	if _, err := conn.Write([]byte{5, method}); err != nil {
		return request, err
	}
	if auth {
		header, err := read(2)
		if err != nil || header[0] != 1 {
			return request, fmt.Errorf("invalid auth header")
		}
		user, err := read(int(header[1]))
		if err != nil {
			return request, err
		}
		size, err := read(1)
		if err != nil {
			return request, err
		}
		pass, err := read(int(size[0]))
		if err != nil {
			return request, err
		}
		if string(user) != socksTestUser || string(pass) != socksTestPass {
			conn.Write([]byte{1, 1})
			return request, fmt.Errorf("invalid credentials")
		}
		if _, err := conn.Write([]byte{1, 0}); err != nil {
			return request, err
		}
	}
	header, err := read(4)
	if err != nil || !bytes.Equal(header[:3], []byte{5, 1, 0}) {
		return request, fmt.Errorf("invalid CONNECT header")
	}
	request.kind = header[3]
	switch request.kind {
	case 1, 4:
		size := net.IPv4len
		if request.kind == 4 {
			size = net.IPv6len
		}
		ip, err := read(size)
		if err != nil {
			return request, err
		}
		request.host = net.IP(ip).String()
	case 3:
		size, err := read(1)
		if err != nil {
			return request, err
		}
		name, err := read(int(size[0]))
		if err != nil {
			return request, err
		}
		request.host = string(name)
	default:
		return request, fmt.Errorf("invalid address type")
	}
	port, err := read(2)
	if err != nil {
		return request, err
	}
	request.port = strconv.Itoa(int(binary.BigEndian.Uint16(port)))
	return request, nil
}

func socksTestURL(scheme, address, password string) string {
	u := url.URL{Scheme: scheme, Host: address}
	if password != "" {
		u.User = url.UserPassword(socksTestUser, password)
	}
	return u.String()
}

func socksTestSender(t *testing.T, proxy string, mock *httptest.Server) *telegram {
	t.Helper()
	t.Setenv("TELEGRAM_BOT_TOKEN", socksTestToken)
	t.Setenv("TELEGRAM_BOT_TOKEN_FILE", "")
	t.Setenv("TELEGRAM_CHAT_ID", socksTestChat)
	t.Setenv("TELEGRAM_MESSAGE_THREAD_ID", "42")
	t.Setenv("TELEGRAM_PROXY_URL_FILE", "")
	t.Setenv("TELEGRAM_PROXY_URL", proxy)
	cfg, err := loadTelegramConfig()
	if err != nil {
		t.Fatalf("load Telegram configuration: %v", err)
	}
	sender := newTelegram(cfg)
	transport, ok := sender.client.Transport.(*http.Transport)
	if !ok {
		t.Fatal("expected a dedicated Telegram HTTP transport")
	}
	roots := x509.NewCertPool()
	roots.AddCert(mock.Certificate())
	transport.TLSClientConfig = &tls.Config{RootCAs: roots}
	t.Cleanup(sender.client.CloseIdleConnections)
	sender.base = mock.URL
	return sender
}

func socksTestTelegram(t *testing.T, onMessage func(string)) *httptest.Server {
	t.Helper()
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Chat   string `json:"chat_id"`
			Thread int    `json:"message_thread_id"`
			Text   string `json:"text"`
		}
		if r.Method != http.MethodPost || r.URL.Path != "/bot"+socksTestToken+"/sendMessage" ||
			json.NewDecoder(r.Body).Decode(&body) != nil || body.Chat != socksTestChat ||
			body.Thread != 42 || body.Text == "" {
			t.Error("malformed Telegram sendMessage")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		onMessage(body.Text)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	t.Cleanup(mock.Close)
	return mock
}

func TestTelegramSOCKSRouting(t *testing.T) {
	for _, test := range []struct {
		name, scheme, network, bind, remote string
		kind                                byte
		auth                                bool
	}{
		{name: "direct"},
		{name: "socks5 IPv4", scheme: "socks5", network: "tcp4", bind: "127.0.0.1:0", kind: 1},
		{name: "socks5 remote DNS", scheme: "socks5", network: "tcp4", bind: "127.0.0.1:0", remote: "telegram.fixture.invalid", kind: 3},
		{name: "socks5h authenticated remote DNS", scheme: "socks5h", network: "tcp4", bind: "127.0.0.1:0", remote: "telegram.fixture.invalid", kind: 3, auth: true},
		{name: "socks5h IPv6", scheme: "socks5h", network: "tcp6", bind: "[::1]:0", remote: "::1", kind: 4},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			mock := socksTestTelegram(t, func(string) { calls.Add(1) })
			upstream := mock.Listener.Addr().String()
			host, port, err := net.SplitHostPort(upstream)
			if err != nil {
				t.Fatal(err)
			}
			ambient := startSocksTestServer(t, "tcp4", "127.0.0.1:0", upstream, false, false)
			for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"} {
				t.Setenv(name, "http://"+ambient.address)
			}
			for _, name := range []string{"NO_PROXY", "no_proxy"} {
				t.Setenv(name, "*")
			}
			var server socksTestServer
			var proxy, password string
			if test.scheme != "" {
				server = startSocksTestServer(t, test.network, test.bind, upstream, test.auth, false)
				if test.auth {
					password = socksTestPass
				}
				proxy = socksTestURL(test.scheme, server.address, password)
			}
			sender := socksTestSender(t, proxy, mock)
			transport := sender.client.Transport.(*http.Transport)
			// HTTP already bypasses loopback in ProxyFromEnvironment, so also
			// verify the transport has no environment-backed proxy function.
			if transport.Proxy != nil {
				t.Fatal("Telegram transport has an ambient proxy hook")
			}
			if test.remote != "" {
				// The mock certificate covers its real loopback endpoint. Keep certificate
				// verification enabled while asking SOCKS to CONNECT to the fixture address.
				transport.TLSClientConfig.ServerName = host
				host = test.remote
				sender.base = "https://" + net.JoinHostPort(host, port)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if err := sender.send(ctx, "alert"); err != nil || calls.Load() != 1 {
				t.Fatalf("Telegram delivery failed; delivered %d, error %v", calls.Load(), err)
			}
			if test.scheme != "" {
				select {
				case request := <-server.requests:
					if request != (socksTestRequest{test.kind, host, port}) {
						t.Fatalf("unexpected CONNECT destination: %+v", request)
					}
				default:
					t.Fatal("HTTPS delivery did not go through the selected SOCKS proxy")
				}
			}
			select {
			case <-ambient.accepted:
				t.Fatal("connection reached an ambient proxy")
			default:
			}
		})
	}
}

func TestTelegramSOCKSFailuresNeverDialDirect(t *testing.T) {
	for _, test := range []string{"wrong password", "unreachable", "client timeout", "context canceled", "untrusted TLS", "wrong TLS host"} {
		t.Run(test, func(t *testing.T) {
			var calls atomic.Int32
			mock := socksTestTelegram(t, func(string) { calls.Add(1) })
			upstream := mock.Listener.Addr().String()
			var server socksTestServer
			password := ""
			switch test {
			case "wrong password":
				server = startSocksTestServer(t, "tcp4", "127.0.0.1:0", upstream, true, false)
				password = "wrong@fixture:password"
			case "unreachable":
				listener, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				server.address = listener.Addr().String()
				listener.Close()
			default:
				server = startSocksTestServer(t, "tcp4", "127.0.0.1:0", upstream, false, test == "client timeout" || test == "context canceled")
			}
			sender := socksTestSender(t, socksTestURL("socks5", server.address, password), mock)
			sender.client.Timeout = 500 * time.Millisecond
			switch test {
			case "untrusted TLS":
				sender.client.Transport.(*http.Transport).TLSClientConfig.RootCAs = nil
			case "wrong TLS host":
				_, port, err := net.SplitHostPort(upstream)
				if err != nil {
					t.Fatal(err)
				}
				sender.base = "https://" + net.JoinHostPort("wrong-certificate.fixture.invalid", port)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if test == "context canceled" {
				sender.client.Timeout = 10 * time.Second
				go func() {
					select {
					case <-server.accepted:
						cancel()
					case <-ctx.Done():
					}
				}()
			}
			body, err := sender.payload("alert")
			if err != nil {
				t.Fatal(err)
			}
			if code, _ := sender.sendOnce(ctx, body); code != 0 || calls.Load() != 0 {
				t.Fatalf("expected transport failure without direct fallback, got code %d and %d deliveries", code, calls.Load())
			}
			switch test {
			case "context canceled":
				if ctx.Err() != context.Canceled {
					t.Fatalf("expected prompt cancellation during the SOCKS handshake, got %v", ctx.Err())
				}
			case "wrong password", "client timeout":
				select {
				case <-server.accepted:
				default:
					t.Fatal("proxy handshake was never attempted")
				}
				if ctx.Err() != nil {
					t.Fatal("client timeout did not end the SOCKS handshake")
				}
			case "untrusted TLS", "wrong TLS host":
				select {
				case <-server.requests:
				default:
					t.Fatal("request did not reach the TLS handshake via SOCKS")
				}
			}
		})
	}
}

func TestTelegramSOCKSRejectsRedirect(t *testing.T) {
	var followed atomic.Int32
	destination := socksTestTelegram(t, func(string) { followed.Add(1) })
	mock := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(mock.Close)
	proxy := startSocksTestServer(t, "tcp4", "127.0.0.1:0", mock.Listener.Addr().String(), false, false)
	sender := socksTestSender(t, socksTestURL("socks5h", proxy.address, ""), mock)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	body, err := sender.payload("alert")
	if err != nil {
		t.Fatal(err)
	}
	if code, _ := sender.sendOnce(ctx, body); code != http.StatusTemporaryRedirect {
		t.Fatalf("expected Telegram redirect refusal, got status %d", code)
	}
	if followed.Load() != 0 || len(proxy.requests) != 1 || len(proxy.accepted) != 1 {
		t.Fatal("Telegram client followed a redirect")
	}
}

func TestTelegramSOCKSOutboxRecoversAfterRestart(t *testing.T) {
	var logs bytes.Buffer
	oldLog := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(oldLog) })

	messages := make(chan string, 2)
	mock := socksTestTelegram(t, func(msg string) { messages <- msg })
	server := startSocksTestServer(t, "tcp4", "127.0.0.1:0", mock.Listener.Addr().String(), true, false)
	const wrongPassword = "outage@fixture:password"
	failedProxy := socksTestURL("socks5h", server.address, wrongPassword)
	sender := socksTestSender(t, failedProxy, mock)
	dir := t.TempDir()
	q := newOutbox(dir, "NLD", sender)
	const alert = "fixture alert pending until proxy recovers"
	if !q.enqueue("TLS", alert) {
		t.Fatal("could not queue fixture alert")
	}

	runWorker := func(q *outbox, condition func() bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		done := make(chan struct{})
		go func() { defer close(done); q.run(ctx) }()
		defer func() { cancel(); <-done }()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			if condition() {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatal("outbox failed to reach expected state")
			case <-ticker.C:
			}
		}
	}
	runWorker(q, func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		return !q.data.RetryAfter.IsZero()
	})
	if len(messages) != 0 {
		t.Fatal("outbox sent the alert during a proxy outage")
	}
	checkSecrets := func(queue *outbox) {
		t.Helper()
		data, err := os.ReadFile(queue.path())
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{socksTestToken, socksTestChat, socksTestUser, socksTestPass, wrongPassword,
			url.UserPassword(socksTestUser, wrongPassword).String(), failedProxy} {
			if bytes.Contains(data, []byte(secret)) || strings.Contains(logs.String(), secret) {
				t.Fatal("credentials in Telegram outbox state or log")
			}
		}
	}
	checkSecrets(q)
	recovered := socksTestSender(t, socksTestURL("socks5h", server.address, socksTestPass), mock)
	q = newOutbox(dir, "NLD", recovered)
	if !q.restored || len(q.data.Items) != 1 || q.data.Items[0].Message != alert || q.data.RetryAfter.IsZero() {
		t.Fatal("pending alert or retry deadline was lost on restart")
	}
	runWorker(q, func() bool {
		q.mu.Lock()
		defer q.mu.Unlock()
		return len(q.data.Items) == 0
	})
	select {
	case message := <-messages:
		if message != alert {
			t.Fatal("proxy delivered a different alert after restart")
		}
	default:
		t.Fatal("outbox acknowledged the alert before delivery")
	}
	checkSecrets(q)
	q = newOutbox(dir, "NLD", recovered)
	if !q.restored || len(q.data.Items) != 0 || len(messages) != 0 {
		t.Fatal("acknowledged alert remained pending or was delivered twice")
	}
}
