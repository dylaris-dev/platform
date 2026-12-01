package database

import (
	"testing"

	"dylaris-core/models"
)

// An account delete removes the files behind these keys, so the list has to be
// the account's own tickets: every uploader's file on them, and nothing the
// account uploaded to somebody else's ticket, whose row survives.
func TestIntegrationAttachmentKeysByUserFollowTheTicketOwner(t *testing.T) {
	_, st := integrationDB(t)
	f := newFixture(t, st)
	other := &models.User{Username: uniqueName("other_"), Password: "x", Email: uniqueName("other_") + "@example.test"}
	if err := st.CreateUser(other); err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	t.Cleanup(func() { st.DeleteUser(other.ID) })
	catID, err := st.CreateTicketCategory(&models.TicketCategory{Name: uniqueName("cat_"), Enabled: true, DefaultPriority: "normal"})
	if err != nil {
		t.Fatalf("CreateTicketCategory: %v", err)
	}
	t.Cleanup(func() { st.DeleteTicketCategory(catID) })

	attach := func(owner, uploader, key string) {
		t.Helper()
		id, err := st.CreateTicket(&models.Ticket{CategoryID: catID, UserID: owner, Title: "files", Status: "open", Priority: "normal"})
		if err != nil {
			t.Fatalf("CreateTicket: %v", err)
		}
		if _, err := st.AddTicketAttachment(&models.TicketAttachment{
			TicketID: id, Filename: "f.txt", Mime: "text/plain", StorageKey: key, UploadedBy: &uploader,
		}); err != nil {
			t.Fatalf("AddTicketAttachment: %v", err)
		}
	}
	mine, theirs, foreign := uniqueName("k_mine_"), uniqueName("k_staff_"), uniqueName("k_foreign_")
	attach(f.user.ID, f.user.ID, mine)
	attach(f.user.ID, other.ID, theirs)
	attach(other.ID, f.user.ID, foreign)

	keys, err := st.ListAttachmentStorageKeysByUser(f.user.ID)
	if err != nil {
		t.Fatalf("ListAttachmentStorageKeysByUser: %v", err)
	}
	got := map[string]bool{}
	for _, k := range keys {
		got[k] = true
	}
	if len(keys) != 2 || !got[mine] || !got[theirs] {
		t.Errorf("keys = %v, want exactly %s and %s", keys, mine, theirs)
	}
}
