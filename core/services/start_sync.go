package services

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"dylaris-core/models"
)

// startSyncWait is how long an unattended restart waits for the settings the
// server reads at boot to be written. A healthy node takes milliseconds. A var
// so tests can shorten it.
var startSyncWait = 5 * time.Second

// syncBeforeRestart runs write for srv for at most startSyncWait, then lets the
// restart go out without it: a node whose disk hangs must not hold back a
// restart, least of all the memory guard's. write sees its ctx end and leaves
// what it has not done to the next start.
func syncBeforeRestart(ctx context.Context, write func(context.Context, *models.Server), srv *models.Server) {
	if write == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, startSyncWait)
	own := *srv // it may still read it when the caller has gone on
	go func() {
		defer cancel()
		write(ctx, &own)
	}()
	<-ctx.Done()
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		log.Printf("restart of server %s: the node did not take its boot settings in %s; restarting without them", srv.UUID, startSyncWait)
	}
}

// perServer keeps one goroutine per server, so a server on a slow node holds
// up nothing but its own next action.
type perServer[K comparable] struct {
	mu   sync.Mutex
	busy map[K]bool
}

// enter reports whether key was free, and takes it.
func (p *perServer[K]) enter(key K) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.busy[key] {
		return false
	}
	if p.busy == nil {
		p.busy = map[K]bool{}
	}
	p.busy[key] = true
	return true
}

func (p *perServer[K]) leave(key K) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.busy, key)
}
