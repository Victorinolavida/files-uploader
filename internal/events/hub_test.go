package events

import "testing"

func TestHubSendsOnlyToTheOwner(t *testing.T) {
	hub := NewHub(nil)
	ana, unsubscribe := hub.Subscribe("ana")
	bob, unsubscribeBob := hub.Subscribe("bob")
	defer unsubscribeBob()

	hub.broadcast(UploadedEvent{UserID: "ana", FileID: "1"})
	if len(ana) != 1 || len(bob) != 0 {
		t.Fatalf("ana got %d events and bob %d, want 1 and 0", len(ana), len(bob))
	}
	if ev := <-ana; ev.FileID != "1" {
		t.Errorf("FileID = %q", ev.FileID)
	}

	unsubscribe()
	hub.broadcast(UploadedEvent{UserID: "ana", FileID: "2"})
	if len(ana) != 0 {
		t.Error("got an event after unsubscribing")
	}
}
