package sshexec

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// testServer is a minimal in-process SSH server. Each incoming exec request
// is routed to handler, which decides stdout/stderr/exit status. This lets
// client_test.go exercise Client.Run against canned and deliberately-broken
// responses without any real network or a real Garage node
// (docs/plans/PHASE_1_GARAGE_INSTALLER.md §6.2).
type testServer struct {
	addr string
}

func startTestServer(t *testing.T, handler func(cmd string) (stdout, stderr string, exitCode uint32)) *testServer {
	t.Helper()

	signer := newTestSigner(t)
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(signer)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go serveConn(conn, cfg, handler)
		}
	}()

	return &testServer{addr: listener.Addr().String()}
}

func serveConn(conn net.Conn, cfg *ssh.ServerConfig, handler func(cmd string) (string, string, uint32)) {
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)

	for newChan := range chans {
		if newChan.ChannelType() != "session" {
			_ = newChan.Reject(ssh.UnknownChannelType, "unsupported channel type")
			continue
		}
		channel, requests, err := newChan.Accept()
		if err != nil {
			continue
		}

		go func() {
			defer channel.Close()
			for req := range requests {
				if req.Type != "exec" {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					continue
				}
				// exec payload: uint32 length-prefixed command string.
				cmd := string(req.Payload[4:])
				if req.WantReply {
					_ = req.Reply(true, nil)
				}

				stdout, stderr, exitCode := handler(cmd)
				_, _ = channel.Write([]byte(stdout))
				_, _ = channel.Stderr().Write([]byte(stderr))
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{exitCode}))
				return
			}
		}()
	}
}

func newTestSigner(t *testing.T) ssh.Signer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating test host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatalf("building signer: %v", err)
	}
	return signer
}

// dialTestClient connects a Client to srv without going through NewClient's
// auth-method discovery (which depends on the real machine's ~/.ssh and
// ssh-agent) — tests use NoClientAuth on the server side instead.
func dialTestClient(t *testing.T, srv *testServer) *Client {
	t.Helper()
	host, portStr, err := net.SplitHostPort(srv.addr)
	if err != nil {
		t.Fatalf("splitting addr: %v", err)
	}

	cfg := &ssh.ClientConfig{
		User:            "test",
		Auth:            []ssh.AuthMethod{ssh.Password("unused")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         2 * time.Second,
	}
	sshClient, err := ssh.Dial("tcp", net.JoinHostPort(host, portStr), cfg)
	if err != nil {
		t.Fatalf("dialing test server: %v", err)
	}
	t.Cleanup(func() { _ = sshClient.Close() })

	return &Client{Host: host, User: "test", client: sshClient}
}

func TestRun_Success(t *testing.T) {
	srv := startTestServer(t, func(cmd string) (string, string, uint32) {
		if !strings.Contains(cmd, "json-api GetClusterStatus") {
			return "", "unexpected command: " + cmd, 1
		}
		return `{"nodes":[]}`, "", 0
	})
	client := dialTestClient(t, srv)

	out, err := client.JSONAPI(context.Background(), "GetClusterStatus")
	if err != nil {
		t.Fatalf("JSONAPI() error = %v", err)
	}
	if string(out) != `{"nodes":[]}` {
		t.Errorf("JSONAPI() = %q, want %q", out, `{"nodes":[]}`)
	}
}

func TestRun_NonZeroExit(t *testing.T) {
	srv := startTestServer(t, func(cmd string) (string, string, uint32) {
		return "", "Error: garage container not found", 1
	})
	client := dialTestClient(t, srv)

	_, err := client.JSONAPI(context.Background(), "GetClusterStatus")
	if err == nil {
		t.Fatal("JSONAPI() error = nil, want non-nil for non-zero exit")
	}
	if !strings.Contains(err.Error(), "garage container not found") {
		t.Errorf("error = %v, want it to include remote stderr", err)
	}
}

func TestRun_MalformedOutputIsNotAClientError(t *testing.T) {
	// The transport succeeding with garbage output is a garage-package
	// concern (json.Unmarshal fails in the garage client, not here) — Run
	// itself should return the bytes as-is without erroring.
	srv := startTestServer(t, func(cmd string) (string, string, uint32) {
		return "not json", "", 0
	})
	client := dialTestClient(t, srv)

	out, err := client.JSONAPI(context.Background(), "GetClusterStatus")
	if err != nil {
		t.Fatalf("JSONAPI() error = %v, want nil (malformed JSON is the caller's problem)", err)
	}
	if string(out) != "not json" {
		t.Errorf("JSONAPI() = %q, want %q", out, "not json")
	}
}

func TestRun_Timeout(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	srv := startTestServer(t, func(cmd string) (string, string, uint32) {
		<-block // never respond within the test's deadline
		return "", "", 0
	})
	client := dialTestClient(t, srv)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	_, err := client.Run(ctx, "docker exec garage /garage json-api GetClusterStatus")
	if err == nil {
		t.Fatal("Run() error = nil, want timeout error")
	}
	if !strings.Contains(err.Error(), "timed out") && !strings.Contains(err.Error(), "context deadline exceeded") {
		t.Errorf("error = %v, want a timeout-flavored error", err)
	}
}

func TestRun_NotConnected(t *testing.T) {
	client := &Client{Host: "nowhere"}
	_, err := client.Run(context.Background(), "docker exec garage /garage json-api GetClusterStatus")
	if err == nil {
		t.Fatal("Run() error = nil, want error for a Client with no underlying connection")
	}
}

// TestShellQuoteSingle_RoundTripsThroughARealShell is the test that
// matters here: for arbitrary bytes (not just the ASCII-safe strings a
// hand-written test would default to), shellQuoteSingle's output must
// survive being parsed by an actual POSIX shell and come back unchanged.
// The real shell is the oracle — a second hand-rolled parser in this test
// could share the same bugs as the implementation and prove nothing.
func TestShellQuoteSingle_RoundTripsThroughARealShell(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh on PATH")
	}

	cases := []string{
		"simple-bucket",
		"bucket with spaces",
		"bucket'with'quotes",
		`bucket"with"doublequotes`,
		"bucket\nwith\nnewlines",
		"bucket$(rm -rf /)with-injection-attempt",
		"bucket;echo pwned;",
		"bucket`backtick`",
		`bucket\with\backslashes`,
		"",
		"'",
		"''''",
	}

	for _, s := range cases {
		t.Run(s, func(t *testing.T) {
			quoted := shellQuoteSingle(s)
			out, err := exec.Command("sh", "-c", "printf '%s' "+quoted).Output()
			if err != nil {
				t.Fatalf("sh -c failed on shellQuoteSingle(%q) = %s: %v", s, quoted, err)
			}
			if string(out) != s {
				t.Errorf("round-trip mismatch:\n  input:    %q\n  quoted:   %s\n  got back: %q", s, quoted, out)
			}
		})
	}
}

// TestJSONAPIWithPayload_BuildsCorrectCommand confirms the assembled
// command has the verb and the shell-quoted payload as the trailing
// argument, using the fake SSH server from above (JSONAPI's tests) rather
// than a real shell — shellQuoteSingle's own correctness is covered
// separately above.
func TestJSONAPIWithPayload_BuildsCorrectCommand(t *testing.T) {
	var receivedCmd string
	srv := startTestServer(t, func(cmd string) (string, string, uint32) {
		receivedCmd = cmd
		return `{"id":"abc123"}`, "", 0
	})
	client := dialTestClient(t, srv)

	payload := []byte(`{"globalAlias":"my-bucket"}`)
	out, err := client.JSONAPIWithPayload(context.Background(), "CreateBucket", payload)
	if err != nil {
		t.Fatalf("JSONAPIWithPayload() error = %v", err)
	}
	if string(out) != `{"id":"abc123"}` {
		t.Errorf("JSONAPIWithPayload() = %q, want the server's response", out)
	}

	wantPrefix := "docker exec garage /garage json-api CreateBucket "
	if !strings.HasPrefix(receivedCmd, wantPrefix) {
		t.Errorf("command = %q, want prefix %q", receivedCmd, wantPrefix)
	}
	wantSuffix := shellQuoteSingle(string(payload))
	if !strings.HasSuffix(receivedCmd, wantSuffix) {
		t.Errorf("command = %q, want suffix %q", receivedCmd, wantSuffix)
	}
}

func TestDockerCommand(t *testing.T) {
	cases := []struct {
		bin, host, want string
	}{
		{"", "", "docker exec garage /garage json-api GetClusterStatus"},
		{"/usr/bin/docker", "", `PATH='/usr/bin':"$PATH" '/usr/bin/docker' exec garage /garage json-api GetClusterStatus`},
		// macOS/Colima: the bin's dir goes on PATH so docker finds
		// docker-credential-osxkeychain beside it.
		{"/usr/local/bin/docker", "unix:///Users/garage/.colima/default/docker.sock",
			`DOCKER_HOST='unix:///Users/garage/.colima/default/docker.sock' PATH='/usr/local/bin':"$PATH" '/usr/local/bin/docker' exec garage /garage json-api GetClusterStatus`},
	}
	for _, c := range cases {
		cl := &Client{DockerBin: c.bin, DockerHost: c.host}
		if got := cl.DockerCommand("exec garage /garage json-api GetClusterStatus"); got != c.want {
			t.Errorf("DockerCommand(bin=%q host=%q) = %q, want %q", c.bin, c.host, got, c.want)
		}
	}
}
