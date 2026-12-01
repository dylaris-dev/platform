package corestorage

import (
	"context"
	"log"
	"time"
)

// AttachmentKeysOfUser reads the storage keys of every attachment on the
// account's tickets. Read BEFORE the user row goes: tickets and attachments
// cascade with it, and nothing else knows where the files are.
func (s *Manager) AttachmentKeysOfUser(userID string) []string {
	if s == nil || s.Store == nil || userID == "" {
		return nil
	}
	// Without core storage nothing can be deleted, so nothing is listed.
	if _, err := s.BuildProvider(PrefixAttachments); err != nil {
		log.Printf("ticket attachments: core storage unavailable, files of %s are not removed: %v", userID, err)
		return nil
	}
	keys, err := s.Store.ListAttachmentStorageKeysByUser(userID)
	if err != nil {
		log.Printf("ticket attachments: cannot list files of %s for storage cleanup: %v", userID, err)
	}
	return keys
}

// DropAttachments removes ticket attachment files whose rows are gone.
// Failures are logged: the account is already deleted and must stay so.
func (s *Manager) DropAttachments(keys []string) {
	if len(keys) == 0 {
		return
	}
	prov, err := s.BuildProvider(PrefixAttachments)
	if err != nil {
		log.Printf("ticket attachments: cannot open core storage to remove %d files: %v", len(keys), err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	for _, k := range keys {
		if err := prov.DeletePath(ctx, k); err != nil {
			log.Printf("ticket attachments: could not delete %s: %v", k, err)
		}
	}
}
