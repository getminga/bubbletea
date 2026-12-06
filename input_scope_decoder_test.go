package tea

import (
	"context"
	"io"
	"os"
	"reflect"
	"testing"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestPresentedInputScopeDecodedMouseReports(t *testing.T) {
	for _, report := range []struct {
		name  string
		tail  string
		event uv.Event
		msg   MouseMsg
	}{
		{"wheel", "<64;4;2M", scopeWheel, MouseWheelMsg(scopeWheel)},
		{"motion", "<32;4;2M", scopeMotion, MouseMotionMsg(scopeMotion)},
		{"release", "<0;4;2m", scopeRelease, MouseReleaseMsg(scopeRelease)},
	} {
		t.Run(report.name, func(t *testing.T) {
			h := newScopeTest(t, normalizeScopeKey)
			a, b := NewView("same cells"), NewView("same cells")
			a.InputScope, b.InputScope = new(InputScope), new(InputScope)
			var aMouse, bMouse []Msg
			a.OnMouse = func(msg MouseMsg) Cmd { aMouse = append(aMouse, msg); return nil }
			b.OnMouse = func(msg MouseMsg) Cmd { bMouse = append(bMouse, msg); return nil }
			old := h.publish(a, true)
			d := newScopeDecoder(t, h.p)
			key := uv.KeyPressEvent{Code: 'x', Text: "x"}

			// Complete a split report under A, but hold its decoded message and following key until B is presented.
			d.write("\x1b[", old)
			d.write(report.tail+"x", old)
			held := d.captured(report.event, old)
			heldKey := d.captured(key, old)
			// A report split across two publications has no authority, even when its coordinates are unchanged.
			d.write("\x1b[", old)
			a.InputScope.Revoke()
			fresh := h.publish(b, false)
			d.write(report.tail+"x", fresh)
			mixed := d.captured(report.event, nil)
			freshKey := d.captured(key, fresh)
			h.dispatch(held, heldKey, mixed, freshKey)
			h.assertMessages([]Msg{KeyPressMsg(key)}, []Msg{MouseClickMsg(scopeClick)})

			d.write("\x1b[", fresh)
			d.write(report.tail, fresh)
			h.dispatch(d.captured(report.event, fresh))
			h.assertMessages([]Msg{report.msg}, []Msg{report.msg})
			if len(aMouse) != 0 || !reflect.DeepEqual(bMouse, []Msg{MouseClickMsg(scopeClick), report.msg}) {
				t.Fatalf("wrong mouse delivery: A=%v B=%v", aMouse, bMouse)
			}
		})
	}
}

func TestPresentedInputScopeDecodedPaste(t *testing.T) {
	h := newScopeTest(t, nil)
	a, b, c := NewView("same cells"), NewView("same cells"), NewView("same cells")
	a.InputScope, b.InputScope, c.InputScope = new(InputScope), new(InputScope), new(InputScope)
	old := h.publish(a, true)
	d := newScopeDecoder(t, h.p)
	d.write("\x1b[200~y", old)
	h.dispatch(d.receive())
	h.assertMessages([]Msg{PasteStartMsg{}}, []Msg{PasteStartMsg{}})
	a.InputScope.Revoke()
	fresh := h.publish(b, false)
	d.write("\u0301\x1b[201~", fresh)
	h.dispatch(d.captured(uv.PasteEvent{Content: "y\u0301"}, old), d.receive())
	// Paste start/end are ordinary control notifications; only the captured content is rejected.
	h.assertMessages([]Msg{PasteEndMsg{}}, []Msg{PasteEndMsg{}})

	d.write("\x1b[200", fresh)
	b.InputScope.Revoke()
	next := h.publish(c, false)
	d.write("~mixed\x1b[201~", next)
	h.dispatch(d.receive(), d.captured(uv.PasteEvent{Content: "mixed"}, nil), d.receive())
	h.assertMessages([]Msg{PasteStartMsg{}, PasteEndMsg{}}, []Msg{PasteStartMsg{}, PasteEndMsg{}})

	d.write("\x1b[200~fresh\x1b[201~\x1b[I", next)
	h.dispatch(d.receive(), d.captured(uv.PasteEvent{Content: "fresh"}, next), d.receive(), d.receive())
	want := []Msg{PasteStartMsg{}, PasteMsg{Content: "fresh"}, PasteEndMsg{}, FocusMsg{}}
	h.assertMessages(want, want)
}

// Use the real terminal reader and an OS pipe. The two acquisition samples delimit each read without relying on sleeps or the escape timeout, so tests can publish a view between split reports.
type scopeDecoder struct {
	t       *testing.T
	tty     *os.File
	events  chan uv.Event
	samples chan *uv.InputCapture
}

func newScopeDecoder(t *testing.T, p *Program) *scopeDecoder {
	t.Helper()
	input, tty, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	d := &scopeDecoder{t: t, tty: tty, events: make(chan uv.Event, 32), samples: make(chan *uv.InputCapture, 4)}
	t.Cleanup(func() { _ = input.Close(); _ = tty.Close() })
	reader, err := uv.NewCapturedCancelReader(input, func() *uv.InputCapture {
		capture := p.presentedInput.Load()
		d.samples <- capture
		return capture
	})
	if err != nil {
		t.Fatal(err)
	}
	terminal := uv.NewTerminalReader(reader, "xterm-256color")
	terminal.EscTimeout = time.Hour
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- terminal.StreamEvents(ctx, d.events) }()
	t.Cleanup(func() {
		cancel()
		reader.Cancel()
		_ = tty.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(time.Second):
			t.Error("terminal reader did not stop")
		}
		_ = reader.Close()
	})
	return d
}

func (d *scopeDecoder) write(raw string, want *uv.InputCapture) {
	d.t.Helper()
	if _, err := io.WriteString(d.tty, raw); err != nil {
		d.t.Fatal(err)
	}
	for range 2 {
		select {
		case sample := <-d.samples:
			if sample != want {
				d.t.Fatalf("read sampled %p, want %p", sample, want)
			}
		case <-time.After(time.Second):
			d.t.Fatal("terminal did not acquire input")
		}
	}
}

func (d *scopeDecoder) receive() Msg {
	d.t.Helper()
	select {
	case event := <-d.events:
		return event
	case <-time.After(time.Second):
		d.t.Fatal("terminal did not decode input")
		return nil
	}
}

func (d *scopeDecoder) captured(event uv.Event, capture *uv.InputCapture) Msg {
	d.t.Helper()
	got := d.receive()
	captured, ok := got.(uv.CapturedInput)
	want := uv.CapturedInput{Event: event, Capture: capture}
	if !ok || captured.Capture != capture || !reflect.DeepEqual(captured.Event, event) {
		d.t.Fatalf("decoded %#v, want %#v", got, want)
	}
	return got
}
