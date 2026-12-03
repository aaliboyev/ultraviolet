//go:build !windows

package uv

import (
	"context"
	"io"
	"testing"
	"time"
)

// readSplit feeds the reader first, then rest after pause, and returns the
// events that come out within wait of the last write.
func readSplit(t *testing.T, first, rest string, pause, wait time.Duration) []Event {
	t.Helper()
	pr, pw := io.Pipe()
	d := NewTerminalReader(pr, "xterm-256color")
	evc := make(chan Event, 64)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = d.StreamEvents(ctx, evc)
	}()
	defer func() {
		cancel()
		_ = pw.Close()
		<-done
	}()

	_, _ = pw.Write([]byte(first))
	time.Sleep(pause)
	if rest != "" {
		_, _ = pw.Write([]byte(rest))
	}
	var got []Event
	deadline := time.After(wait)
	for {
		select {
		case ev := <-evc:
			got = append(got, ev)
		case <-deadline:
			return got
		}
	}
}

// An SGR mouse report whose rest arrives after the escape timeout is still one
// mouse event. A terminal whose input queue filled while the program was busy
// writes the start of a report, then the rest on its next turn; flushed at the
// escape timeout, the start came out as escape or unknown and the rest was
// typed as keys.
func TestMouseReportFinishedLateIsOneEvent(t *testing.T) {
	for _, cut := range []int{3, 7, 11} {
		report := "\x1b[<35;14;62M"
		got := readSplit(t, report[:cut], report[cut:], 200*time.Millisecond, 200*time.Millisecond)
		if len(got) != 1 {
			t.Fatalf("cut after %d bytes: %d events, want one motion: %s", cut, len(got), typesOf(got))
		}
		if m, ok := got[0].(MouseMotionEvent); !ok || m.X != 13 || m.Y != 61 {
			t.Fatalf("cut after %d bytes: got %#v, want motion at 13,61", cut, got[0])
		}
	}
}

// A report that never ends is given up on after mouseReportTimeout, so the
// reader does not hold input forever.
func TestUnfinishedMouseReportIsFlushedInTheEnd(t *testing.T) {
	got := readSplit(t, "\x1b[<35;14", "", 0, mouseReportTimeout+300*time.Millisecond)
	if len(got) == 0 {
		t.Fatal("an unfinished report was held past mouseReportTimeout")
	}
}

// A lone escape is still the escape key at the escape timeout.
func TestLoneEscapeIsStillEscape(t *testing.T) {
	got := readSplit(t, "\x1b", "", 0, 4*DefaultEscTimeout)
	if len(got) != 1 {
		t.Fatalf("got %s, want one key", typesOf(got))
	}
	if k, ok := got[0].(KeyPressEvent); !ok || k.Code != KeyEscape {
		t.Fatalf("got %#v, want escape", got[0])
	}
}

// A report cut right after its ESC or ESC [ that followed other reports in the
// same read is still one mouse event.
func TestMouseReportCutAfterEscapeIsOneEvent(t *testing.T) {
	for _, cut := range []int{1, 2} {
		report := "\x1b[<35;14;62M"
		got := readSplit(t, "\x1b[<35;13;64M"+report[:cut], report[cut:], 200*time.Millisecond, 200*time.Millisecond)
		if len(got) != 2 {
			t.Fatalf("cut after %d bytes: %s, want two motions", cut, typesOf(got))
		}
		if m, ok := got[1].(MouseMotionEvent); !ok || m.X != 13 || m.Y != 61 {
			t.Fatalf("cut after %d bytes: got %#v, want motion at 13,61", cut, got[1])
		}
	}
}

// An escape typed during mouse motion is still the escape key.
func TestEscapeAmongMouseReportsIsEscape(t *testing.T) {
	got := readSplit(t, "\x1b[<35;13;64M\x1b", "\x1b[<35;14;62M", 200*time.Millisecond, 200*time.Millisecond)
	if len(got) != 3 {
		t.Fatalf("got %s, want motion, escape, motion", typesOf(got))
	}
	if k, ok := got[1].(KeyPressEvent); !ok || k.Code != KeyEscape {
		t.Fatalf("got %#v, want escape", got[1])
	}
}

// The rest of a report whose ESC already went out alone as the escape key, as
// a multiplexer forwards a report it gave up on, is still a mouse event.
func TestMouseReportAfterLoneEscapeIsMouse(t *testing.T) {
	got := readSplit(t, "\x1b", "[<0;13;64m", 120*time.Millisecond, 200*time.Millisecond)
	if len(got) != 2 {
		t.Fatalf("got %s, want escape then release", typesOf(got))
	}
	if _, ok := got[1].(MouseReleaseEvent); !ok {
		t.Fatalf("got %#v, want a release", got[1])
	}
}

// Brackets typed after the escape key stay text.
func TestBracketsAfterEscapeAreText(t *testing.T) {
	got := readSplit(t, "\x1b", "[a", 120*time.Millisecond, 200*time.Millisecond)
	if len(got) != 3 {
		t.Fatalf("got %s, want escape, [, a", typesOf(got))
	}
}

// The escape key followed by a report that is cut anywhere is the escape key
// and one mouse event.
func TestEscapeThenCutReportIsEscapeAndMouse(t *testing.T) {
	report := "\x1b[<35;14;62M"
	for _, cut := range []int{2, 3, 7} {
		got := readSplit(t, "\x1b"+report[:cut], report[cut:], 120*time.Millisecond, 200*time.Millisecond)
		if len(got) != 2 {
			t.Fatalf("cut after %d bytes: %s, want escape and motion", cut, typesOf(got))
		}
		if _, ok := got[1].(MouseMotionEvent); !ok {
			t.Fatalf("cut after %d bytes: got %#v, want motion", cut, got[1])
		}
	}
}
