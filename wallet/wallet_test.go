package wallet

import (
	"sync"
	"testing"
)

func TestNew(t *testing.T) {
	w := New(100.0)
	bal, history := w.Debit(0, Entry{})
	if bal != 100.0 {
		t.Errorf("expected initial balance 100.0, got %f", bal)
	}
	if len(history) != 1 {
		t.Errorf("expected 1 entry after debit, got %d", len(history))
	}
}

func TestDebit(t *testing.T) {
	w := New(100.0)
	bal, history := w.Debit(10.5, Entry{UserMsg: "hello"})
	if bal != 89.5 {
		t.Errorf("expected balance 89.5, got %f", bal)
	}
	if len(history) != 1 {
		t.Errorf("expected 1 history entry, got %d", len(history))
	}
	if history[0].UserMsg != "hello" {
		t.Errorf("expected history entry UserMsg 'hello', got '%s'", history[0].UserMsg)
	}
}

func TestDebitMultiple(t *testing.T) {
	w := New(100.0)
	w.Debit(10.0, Entry{})
	w.Debit(20.0, Entry{})
	bal, history := w.Debit(5.0, Entry{})
	if bal != 65.0 {
		t.Errorf("expected balance 65.0, got %f", bal)
	}
	if len(history) != 3 {
		t.Errorf("expected 3 history entries, got %d", len(history))
	}
}

func TestReset(t *testing.T) {
	w := New(100.0)
	w.Debit(50.0, Entry{})
	w.Reset(100.0)
	bal, history := w.Debit(0, Entry{})
	if bal != 100.0 {
		t.Errorf("expected balance 100.0 after reset, got %f", bal)
	}
	if len(history) != 1 {
		t.Errorf("expected 1 entry after reset + debit, got %d", len(history))
	}
}

func TestTopup(t *testing.T) {
	w := New(100.0)
	got := w.Topup(50.0)
	if got != 150.0 {
		t.Errorf("expected 150.0, got %f", got)
	}
}

func TestTopupMultiple(t *testing.T) {
	w := New(0.0)
	w.Topup(50.0)
	got := w.Topup(100.0)
	if got != 150.0 {
		t.Errorf("expected 150.0, got %f", got)
	}
}

func TestBalance(t *testing.T) {
	w := New(75.0)
	if got := w.Balance(); got != 75.0 {
		t.Errorf("expected 75.0, got %f", got)
	}
	w.Debit(25.0, Entry{})
	if got := w.Balance(); got != 50.0 {
		t.Errorf("expected 50.0 after debit, got %f", got)
	}
}

func TestTopupAfterDebit(t *testing.T) {
	w := New(100.0)
	w.Debit(80.0, Entry{})
	got := w.Topup(50.0)
	if got != 70.0 {
		t.Errorf("expected 70.0 after debit then topup, got %f", got)
	}
}

func TestConcurrentDebit(t *testing.T) {
	const goroutines = 50
	const debitAmount = 1.0

	w := New(float64(goroutines) * debitAmount)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			w.Debit(debitAmount, Entry{})
		}()
	}
	wg.Wait()

	if got := w.Balance(); got != 0.0 {
		t.Errorf("expected balance 0.0 after concurrent debits, got %f", got)
	}
}

func TestConcurrentTopup(t *testing.T) {
	const goroutines = 50
	const topupAmount = 2.0

	w := New(0.0)
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for range goroutines {
		go func() {
			defer wg.Done()
			w.Topup(topupAmount)
		}()
	}
	wg.Wait()

	expected := float64(goroutines) * topupAmount
	if got := w.Balance(); got != expected {
		t.Errorf("expected balance %f after concurrent topups, got %f", expected, got)
	}
}

func TestDebitReturnsCopy(t *testing.T) {
	w := New(100.0)
	_, history := w.Debit(1.0, Entry{UserMsg: "a"})
	history[0].UserMsg = "mutated"
	_, history2 := w.Debit(1.0, Entry{UserMsg: "b"})
	if history2[0].UserMsg == "mutated" {
		t.Error("Debit should return a copy, not a reference to internal history")
	}
}
