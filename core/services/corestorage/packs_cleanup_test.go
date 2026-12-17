package corestorage

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"dylaris-core/storage/modpack"
	"dylaris-core/store"
)

type dropStore struct{ store.Store }

func (dropStore) CountModversionsByStorageKey(string) (int, error) { return 0, nil }

// hangingProvider never answers for some keys.
type hangingProvider struct {
	modpack.ModpackStorageProvider
	mu      sync.Mutex
	deleted map[string]bool
}

func (p *hangingProvider) Delete(ctx context.Context, key string) error {
	if len(key) > 11 && key[:11] == "packs/hang/" {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted[key] = true
	return nil
}

// One deadline covered every object of a pack, so whatever came after it ran
// out stayed for good: the rows naming those objects are already gone.
func TestDropPackObjectsGivesEachObjectItsOwnTime(t *testing.T) {
	p := &hangingProvider{deleted: map[string]bool{}}
	objs := []string{"packs/hang/1", "packs/hang/2"}
	for i := range 100 {
		objs = append(objs, fmt.Sprintf("packs/o/%d.zip", i), fmt.Sprintf("packs/o/%d.zip", i))
	}
	(&Manager{Store: dropStore{}}).dropPackObjects(p, objs, 50*time.Millisecond)
	if len(p.deleted) != 100 {
		t.Errorf("%d of 100 objects deleted after two that hung", len(p.deleted))
	}
}
