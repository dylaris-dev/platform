package nodeops

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	nodegrpc "dylaris-core/grpc"
	pb "dylaris-proto/node"
)

// MaxOpenFileBytes is the most a file may hold to be opened as text. Opening
// collects the whole file in Core's memory, and there was no limit at all: a
// user with read access to one server's files could open a region file or a
// backup of several gigabytes and take Core down for every tenant. A file this
// large is not one anybody edits in a browser; it is downloaded.
const MaxOpenFileBytes = 10 << 20

var ErrFileTooLargeToOpen = errors.New("this file is too large to open here (over 10 MB); download it instead")

// ErrTransferIncomplete is a stream that ended without the node's final
// TransferDone: the node went away, or the read stalled and was ended. What
// arrived is a PART of the file, and an editor that saved it would cut it.
var ErrTransferIncomplete = errors.New("the node stopped sending before the file was complete; try again")

// ErrNodeReadTimeout is a read the node did not finish in time, though its
// connection is up: a disk or mount that hangs there, or an agent that does
// not answer.
var ErrNodeReadTimeout = errors.New("the node did not send the file in time; try again")

var ErrGzipTooLargeToOpen = errors.New("this file is over 10 MB once decompressed, too large to open here; download it instead")

var ErrGzipCorrupt = errors.New("this .gz file could not be decompressed; it is damaged or not gzip. Download it instead")

// ReadErrStatus is the HTTP status for an error from CollectNodeFile or
// DecodeOpenedFile.
func ReadErrStatus(err error) int {
	switch {
	case errors.Is(err, ErrFileTooLargeToOpen), errors.Is(err, ErrGzipTooLargeToOpen):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrGzipCorrupt):
		return http.StatusUnprocessableEntity
	}
	return http.StatusBadGateway
}

// DecodeOpenedFile turns a collected file into what the editor shows. A .gz
// (rotated server logs are latest.log -> 2026-10-09-1.log.gz) is decompressed,
// bounded by max like any opened file so a small archive cannot inflate into
// gigabytes in Core's memory, and is readonly: saving the text back would
// replace the archive with plain text.
func DecodeOpenedFile(path string, data []byte, max int) (content []byte, readonly bool, err error) {
	if !strings.HasSuffix(strings.ToLower(path), ".gz") {
		return data, false, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, true, ErrGzipCorrupt
	}
	out, err := io.ReadAll(io.LimitReader(zr, int64(max)+1))
	if err != nil {
		return nil, true, ErrGzipCorrupt
	}
	if len(out) > max {
		return nil, true, ErrGzipTooLargeToOpen
	}
	return out, true, nil
}

// OpenFileTimeout bounds a read of up to MaxOpenFileBytes for somebody
// waiting in the browser. Generous, as a customer's node may have a slow uplink.
const OpenFileTimeout = 2 * time.Minute

// CollectNodeFile gathers a streamed node read into memory, up to max bytes
// and for at most timeout in all: the stream staying up says nothing about the
// disk behind it, and a read the node never answers would wait for as long as
// the connection lives. A node error comes back as the second result; going
// over max is ErrFileTooLargeToOpen, over timeout ErrNodeReadTimeout. The
// caller's CleanupRequest stops the stream.
func CollectNodeFile(ch <-chan *pb.NodeMessage, max int, timeout time.Duration) ([]byte, *pb.OpError, error) {
	var buf bytes.Buffer
	complete := false
	deadline := time.After(timeout)
	for {
		var resp *pb.NodeMessage
		ok := false
		select {
		case resp, ok = <-ch:
		case <-deadline:
			return nil, nil, ErrNodeReadTimeout
		}
		if !ok {
			break
		}
		if e := resp.GetError(); e != nil {
			return nil, e, nil
		}
		if nodegrpc.IsFinalTransferDone(resp) {
			complete = true
		}
		if chunk := resp.GetChunk(); chunk != nil {
			if buf.Len()+len(chunk.Data) > max {
				return nil, nil, ErrFileTooLargeToOpen
			}
			buf.Write(chunk.Data)
		}
	}
	if !complete {
		return nil, nil, ErrTransferIncomplete
	}
	return buf.Bytes(), nil, nil
}

// NodeErrorStatus is the HTTP status Core answers with for a node's error.
//
// The node's code was passed through as it came. A node can be a customer's
// own machine, and a 401 from it is what the panel reads as "your session
// ended": everyone browsing files on that node was signed out on every
// attempt. A code outside the HTTP range made WriteHeader panic. The codes a
// file operation honestly produces pass; anything else is a bad gateway.
func NodeErrorStatus(code int32) int {
	switch c := int(code); c {
	case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
		http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusTooManyRequests,
		http.StatusInternalServerError, http.StatusNotImplemented, http.StatusServiceUnavailable,
		http.StatusInsufficientStorage:
		return c
	}
	return http.StatusBadGateway
}

// RefuseIncomplete ends a download whose stream closed without the node's
// final TransferDone. Before the body started that is an honest 502; after it,
// the connection is aborted, so the browser reports a failed download instead
// of saving a truncated file as a finished one.
func RefuseIncomplete(w http.ResponseWriter, complete, bodyStarted bool) {
	if complete {
		return
	}
	if !bodyStarted {
		w.Header().Del("Content-Disposition")
		http.Error(w, ErrTransferIncomplete.Error(), http.StatusBadGateway)
		return
	}
	panic(http.ErrAbortHandler)
}

// RefuseNodeError ends a download the node reported failed. The metadata
// frame stages the attachment headers before any body exists, so "headers
// set" is not "body started": until a byte is out there is still a status to
// send, without the attachment header that would save the error as the file.
// After that only an abort keeps the browser from calling the download done.
func RefuseNodeError(w http.ResponseWriter, e *pb.OpError, bodyStarted bool) {
	if !bodyStarted {
		w.Header().Del("Content-Disposition")
		http.Error(w, e.Message, NodeErrorStatus(e.Code))
		return
	}
	panic(http.ErrAbortHandler)
}

// nodeWriteConfirmTimeout bounds the wait for the node to commit a written
// file: a rename on its own disk, so seconds at most.
const nodeWriteConfirmTimeout = 30 * time.Second

// ConfirmNodeWrite waits for the node's answer to a write's TransferDone (see
// NodeConnection.AwaitReply) and turns it into what the caller answers. ok is
// false with a status and message when the node refused or never confirmed.
func ConfirmNodeWrite(wait func(time.Duration) (*pb.NodeMessage, error)) (status int, message string, ok bool) {
	resp, err := wait(nodeWriteConfirmTimeout)
	if err != nil {
		return http.StatusBadGateway, "The node did not confirm the file was written: " + err.Error(), false
	}
	if e := resp.GetError(); e != nil {
		return NodeErrorStatus(e.Code), e.Message, false
	}
	return 0, "", true
}
