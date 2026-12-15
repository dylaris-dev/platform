package storageapi

import (
	"context"
	"errors"
	"testing"

	"dylaris-core/services"
	"dylaris-core/services/corestorage"
)

// The core-storage data set walks its whole source root. A target nested in
// it (or around it) is listed into the manifest on a re-run, and deleteSource
// then removes live objects of the new storage (C2-170). A prefix with a
// trailing slash makes the root provider address other keys than the
// namespace readers (C2-169): "p/" + "/" + "" trims to "p", while readers use
// "p//ticket-attachments".
func TestResolveTargetCoreStorageRefusesNestedAndSlashSuffixedLocations(t *testing.T) {
	s3src := func(prefix string) map[string]string {
		return map[string]string{
			corestorage.KeyBackend: "s3", corestorage.KeyS3Endpoint: "https://s3.example.com",
			corestorage.KeyS3Bucket: "dylaris", corestorage.KeyS3AccessKey: "k",
			corestorage.KeyS3SecretKey: "s", corestorage.KeyS3Prefix: prefix,
		}
	}
	s3tgt := func(bucket, prefix string) services.StorageTargetConfig {
		return services.StorageTargetConfig{Backend: "s3", S3Endpoint: "https://s3.example.com",
			S3Bucket: bucket, S3AccessKey: "k", S3SecretKey: "s", S3Prefix: prefix}
	}
	tests := []struct {
		name       string
		src        map[string]string
		tgt        services.StorageTargetConfig
		wantNested bool
		wantErr    bool
	}{
		{"bucket root to a prefix in it", s3src(""), s3tgt("dylaris", "backup"), true, true},
		{"prefix to a sub-prefix of it", s3src("a"), s3tgt("dylaris", "a/b"), true, true},
		{"prefix to its parent", s3src("a/b"), s3tgt("dylaris", "a"), true, true},
		{"sibling prefix is fine", s3src("a"), s3tgt("dylaris", "ab"), false, false},
		{"other bucket is fine", s3src(""), s3tgt("other", "backup"), false, false},
		{"target prefix with a trailing slash", s3src("a"), s3tgt("other", "dylaris/"), false, true},
		{"source prefix with a trailing slash", s3src("dylaris/"), s3tgt("other", "x"), false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			fs := newStorageMigrationFakeStore()
			for k, v := range tc.src {
				fs.kv[k] = v
			}
			res := newResolver(testDeps(Deps{Store: fs}))
			_, _, err := res.ResolveTarget(context.Background(), CoreStorageDataSetID, tc.tgt)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ResolveTarget err = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantNested && !errors.Is(err, corestorage.ErrTargetNestedLocation) {
				t.Errorf("err = %v, want ErrTargetNestedLocation", err)
			}
		})
	}

	t.Run("host path nested in the source", func(t *testing.T) {
		root := storageMigrationTestRoot(t, "root")
		fs := newStorageMigrationFakeStore()
		fs.kv[corestorage.KeyBackend] = "path"
		fs.kv[corestorage.KeyPath] = root
		fs.kv[corestorage.KeyPathConfirm] = "true"
		res := newResolver(testDeps(Deps{Store: fs}))
		_, _, err := res.ResolveTarget(context.Background(), CoreStorageDataSetID, services.StorageTargetConfig{
			Backend: "path", Path: root + "/new", PathConfirmed: true,
		})
		if !errors.Is(err, corestorage.ErrTargetNestedLocation) {
			t.Fatalf("ResolveTarget err = %v, want ErrTargetNestedLocation", err)
		}
	})
}
