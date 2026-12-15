package main

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/pkg/sftp"
)

// setstatSizeRequest returns the Setstat request pkg/sftp itself builds for a
// truncate of path to size. Since pkg/sftp v1.13.13 the attribute flags live in
// an unexported field that only the packet decoder fills, so a hand-built
// &sftp.Request{Method: "Setstat", Flags: ...} no longer carries a size. The
// request is captured from a real client/server round trip over a pipe, then
// detached from the server's context and given the caller's path verbatim.
func setstatSizeRequest(t *testing.T, path string, size uint64) *sftp.Request {
	t.Helper()
	return setstatRequest(t, path, func(c *sftp.Client, p string) error { return c.Truncate(p, int64(size)) })
}

// setstatTimesRequest is setstatSizeRequest for a change of access and
// modification times only.
func setstatTimesRequest(t *testing.T, path string) *sftp.Request {
	t.Helper()
	ts := time.Unix(1700000000, 0)
	return setstatRequest(t, path, func(c *sftp.Client, p string) error { return c.Chtimes(p, ts, ts) })
}

func setstatRequest(t *testing.T, path string, do func(*sftp.Client, string) error) *sftp.Request {
	t.Helper()
	clientR, serverW := io.Pipe()
	serverR, clientW := io.Pipe()

	captured := make(chan *sftp.Request, 1)
	server := sftp.NewRequestServer(pipeRWC{serverR, serverW}, sftp.Handlers{
		FileCmd: captureCmder(func(r *sftp.Request) error {
			captured <- r.WithContext(context.Background())
			return nil
		}),
	})
	go server.Serve()

	client, err := sftp.NewClientPipe(clientR, clientW)
	if err != nil {
		t.Fatal(err)
	}
	// Close the pipes first: client.Close waits for its receive loop, which only
	// ends when the server side of the pipe is gone.
	defer func() {
		serverW.Close()
		clientW.Close()
		client.Close()
		server.Close()
	}()
	if err := do(client, "/"+path); err != nil {
		t.Fatal(err)
	}
	select {
	case r := <-captured:
		r.Filepath = path
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("no Setstat request reached the handler")
		return nil
	}
}

type captureCmder func(*sftp.Request) error

func (f captureCmder) Filecmd(r *sftp.Request) error { return f(r) }

type pipeRWC struct {
	*io.PipeReader
	*io.PipeWriter
}

func (p pipeRWC) Close() error {
	p.PipeReader.Close()
	return p.PipeWriter.Close()
}
