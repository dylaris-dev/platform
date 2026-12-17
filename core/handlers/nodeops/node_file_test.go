package nodeops

import (
	"errors"
	"sync"
	"testing"
	"time"

	nodegrpc "dylaris-core/grpc"
	pb "dylaris-proto/node"
)

// silentNode takes every message and answers none, as a node whose disk or
// mount hangs does: its stream stays healthy.
type silentNode struct {
	pb.NodeService_NodeConnectServer
	mu       sync.Mutex
	canceled bool
}

func (s *silentNode) Send(m *pb.NodeMessage) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m.GetFlowCredit().GetCancel() {
		s.canceled = true
	}
	return nil
}

// A read the node never answers held its caller for as long as the stream
// lived. It has to end, with an error, and take the request with it.
func TestReadNodeFileStringEndsWhenTheNodeNeverFinishes(t *testing.T) {
	old := nodeFileReadTimeout
	nodeFileReadTimeout = 50 * time.Millisecond
	defer func() { nodeFileReadTimeout = old }()

	for name, drip := range map[string]bool{"no answer": false, "a trickle that never ends": true} {
		t.Run(name, func(t *testing.T) {
			node := &silentNode{}
			reg := nodegrpc.NewRegistry()
			conn := reg.Register(7, "tok", node)
			defer reg.Unregister(7, conn)
			if drip {
				stop := make(chan struct{})
				defer close(stop)
				inner := node
				conn.Stream = dripNode{silentNode: inner, conn: conn, stop: stop}
			}
			done := make(chan error, 1)
			go func() {
				_, _, err := ReadNodeFileString(reg, 7, "srv", "main/server.properties")
				done <- err
			}()
			select {
			case err := <-done:
				if !errors.Is(err, ErrNodeReadTimeout) {
					t.Fatalf("err = %v, want the read timeout", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("the read never returned")
			}
			for end := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				node.mu.Lock()
				canceled := node.canceled
				node.mu.Unlock()
				if canceled {
					break
				}
				if time.Now().After(end) {
					t.Fatal("the node was not told to drop the read")
				}
			}
		})
	}
}

// dripNode answers a read with one byte every few milliseconds, forever.
type dripNode struct {
	*silentNode
	conn *nodegrpc.NodeConnection
	stop chan struct{}
}

func (d dripNode) Send(m *pb.NodeMessage) error {
	if m.GetReadReq() != nil {
		go func() {
			for {
				select {
				case <-d.stop:
					return
				case <-time.After(2 * time.Millisecond):
					d.conn.RouteResponse(&pb.NodeMessage{RequestId: m.RequestId, Payload: &pb.NodeMessage_Chunk{Chunk: &pb.DataChunk{Data: []byte("x")}}})
				}
			}
		}()
	}
	return d.silentNode.Send(m)
}
