package provider

import (
	"errors"
	"testing"
)

func TestTabKeepsRoomForAttemptsInProgress(t *testing.T) {
	m := &Model{cap: 10, most: 4}
	a, err := m.Open()
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Open()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(); !errors.Is(err, ErrCap) {
		t.Fatal("a third attempt started with $2 free", err)
	}
	a.Spend(1)
	if _, err := m.Open(); err == nil {
		t.Fatal("spending what was set aside freed money")
	}
	a.Close()
	c, err := m.Open()
	if err != nil {
		t.Fatal("closing did not give back the rest:", err)
	}
	c.Close()
	b.Spend(6)
	b.Close()
	if m.held != 0 || m.spent != 7 || m.most != 6 {
		t.Fatalf("%+v", m)
	}
	if _, err := m.Open(); err == nil {
		t.Fatal("started with $3 free after a $6 attempt")
	}
}
