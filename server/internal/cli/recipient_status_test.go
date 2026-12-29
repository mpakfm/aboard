package cli

import "testing"

func TestRecipientTextQualifiesUnconfirmedDelivery(t *testing.T) {
	applied := "focused"
	notes := []recipientNote{
		{Name: "reported", Outcome: outcomeNow, Delivery: &applied},
		{Name: "unknown", Outcome: outcomeNow},
		{Name: "silent", Outcome: outcomeNoSession, Delivery: &applied},
	}
	want := "@reported gets it now. @silent has unknown session status. The message is in its inbox. Automatic delivery to @unknown is unconfirmed.\n"
	if got := recipientsText(notes); got != want {
		t.Fatalf("recipient text = %q, want %q", got, want)
	}
}
