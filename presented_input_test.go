package tea

import (
	"bytes"
	"errors"
	"io"
	"os"
	"testing"
	"time"
)

func TestPresentedInputKeepsTheKeyViewFromInputAcquisition(t *testing.T) {
	r1, r2 := NewView("Same visible request"), NewView("Same visible request")
	r1.InputBinding = NewInputBinding(func(key KeyPressMsg) Msg { return presentedTestKey{offer: 1, text: key.String()} }, nil)
	r2.InputBinding = NewInputBinding(func(key KeyPressMsg) Msg { return presentedTestKey{offer: 2, text: key.String()} }, nil)
	testQueuedPresentedInput(t, r1, r2, "y", "y", false)
}

func TestPresentedInputKeepsTheClickViewFromInputAcquisition(t *testing.T) {
	r1, r2 := NewView("First target"), NewView("Other target at same position")
	mouse := func(offer int) func(MouseMsg) Cmd {
		return func(msg MouseMsg) Cmd {
			click := msg.(MouseClickMsg).Mouse()
			return func() Msg { return presentedTestKey{offer: offer, text: click.String()} }
		}
	}
	r1.OnMouse, r2.OnMouse = mouse(1), mouse(2)
	testQueuedPresentedInput(t, r1, r2, "\x1b[<0;4;2M", "left", true)
}

func TestPresentedInputKeepsThePasteViewFromInputAcquisition(t *testing.T) {
	r1, r2 := NewView("Same menu"), NewView("Same menu")
	r1.InputBinding = NewInputBinding(nil, func(paste PasteMsg) Msg {
		return presentedTestKey{offer: 1, text: paste.Content}
	})
	r2.InputBinding = NewInputBinding(nil, func(paste PasteMsg) Msg {
		return presentedTestKey{offer: 2, text: paste.Content}
	})
	testQueuedPresentedInput(t, r1, r2, "\x1b[200~y\u0301\x1b[201~", "y\u0301", false)
}

func TestPresentedInputDoesNotPromoteUnboundPasteToABoundView(t *testing.T) {
	p := NewProgram(presentedTestModel{}, WithPresentedInput())
	r := newCursedRenderer(io.Discard, nil, 20, 5)
	r.presentedInput = p.presentedInput
	p.renderer = r
	r.render(NewView("Same visible text"))
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	old := resolveCapturedInput(p.presentedInput.Load())
	paste := PasteMsg{Content: "ordinary text"}
	if got := p.bindCapturedInput(old, paste); got != paste {
		t.Fatalf("paste in an unchanged ordinary pane was lost: %v", got)
	}

	next := NewView("Same visible text")
	next.InputBinding = NewInputBinding(nil, func(paste PasteMsg) Msg { return "bound: " + paste.Content })
	r.render(next)
	if got := p.bindCapturedInput(old, paste); got != nil {
		t.Fatalf("raw paste reached a pending bound recipient: %v", got)
	}
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if got := p.bindCapturedInput(old, paste); got != nil {
		t.Fatalf("raw paste reached a presented bound recipient: %v", got)
	}
	if got := p.bindCapturedInput(resolveCapturedInput(p.presentedInput.Load()), paste); got != "bound: ordinary text" {
		t.Fatalf("fresh bound paste didn't use the callback: %v", got)
	}

	r.render(NewView("Different ordinary view"))
	if got := p.bindCapturedInput(old, paste); got != paste {
		t.Fatalf("existing unbound paste routing changed: %v", got)
	}
}

func testQueuedPresentedInput(t *testing.T, firstView, nextView View, raw, reported string, wantDraw bool) {
	t.Helper()
	seen := make(chan presentedTestKey, 2)
	inFilter := make(chan struct{})
	resume := make(chan struct{})
	defer func() {
		if resume != nil {
			close(resume)
		}
	}()
	var first = true
	blocked := resume
	input, tty, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = input.Close(); _ = tty.Close() })
	out := &bytes.Buffer{}
	model := presentedTestModel{reported: seen}
	p := NewProgram(model, WithInput(input), WithOutput(out), WithPresentedInput(), WithFilter(func(_ Model, msg Msg) Msg {
		if first {
			first = false
			close(inFilter)
			<-blocked
		}
		return msg
	}))
	r := newCursedRenderer(out, nil, 20, 5)
	r.presentedInput = p.presentedInput
	p.renderer = r
	r.render(firstView)
	if _, err := r.flush(false); err != nil {
		t.Fatal(err)
	}
	if err := p.initInputReader(false); err != nil {
		t.Fatal(err)
	}
	cmds := make(chan Cmd)
	commandsDone := p.handleCommands(cmds)
	t.Cleanup(func() {
		p.cancel()
		_ = tty.Close()
		p.waitForReadLoop()
		<-commandsDone
	})
	done := make(chan error, 1)
	go func() {
		_, err := p.eventLoop(model, cmds)
		done <- err
	}()

	if _, err := io.WriteString(tty, raw); err != nil {
		t.Fatal(err)
	}
	select {
	case <-inFilter:
	case <-time.After(time.Second):
		t.Fatal("terminal input never reached the filter")
	}
	// The key case changes only binding identity, which cannot require terminal output.
	before := out.Len()
	r.render(nextView)
	if drew, err := r.flush(false); err != nil || drew != wantDraw || !wantDraw && out.Len() != before {
		t.Fatalf("unexpected terminal draw after changing the binding: drew=%v err=%v", drew, err)
	}
	close(resume)
	resume = nil
	assertPresentedTestKey(t, seen, presentedTestKey{offer: 1, text: reported})

	// Update has submitted another view, but a pending view has no authority until it flushes.
	if _, err := io.WriteString(tty, raw); err != nil {
		t.Fatal(err)
	}
	assertPresentedTestKey(t, seen, presentedTestKey{offer: 2, text: reported})
	go p.Send(Quit())
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("program did not stop")
	}
}

func TestPresentedInputNeverPublishesAFailedWrite(t *testing.T) {
	for _, scenario := range []struct {
		name string
		err  error
	}{
		{name: "short write", err: nil},
		{name: "failed write", err: io.ErrClosedPipe},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			p := NewProgram(presentedTestModel{}, WithPresentedInput())
			w := &presentedTestWriter{}
			r := newCursedRenderer(w, nil, 20, 5)
			r.presentedInput = p.presentedInput
			first := NewView("R1")
			first.InputBinding = NewInputBinding(func(KeyPressMsg) Msg { return "R1" }, nil)
			r.render(first)
			if _, err := r.flush(false); err != nil {
				t.Fatal(err)
			}
			before := resolveCapturedInput(p.presentedInput.Load())
			w.duringWrite = func() {
				during := resolveCapturedInput(p.presentedInput.Load())
				if received := p.bindCapturedInput(during, KeyPressMsg(Key{Code: 'y'})); received != nil {
					t.Errorf("an overlapping input acquired authority: %v", received)
				}
				if during.accepts(MouseClickMsg(Mouse{Button: MouseLeft})) {
					t.Error("an overlapping pointer press acquired a target")
				}
			}
			w.partial = true
			w.err = scenario.err
			next := NewView("R2")
			next.InputBinding = NewInputBinding(func(KeyPressMsg) Msg { return "R2" }, nil)
			r.render(next)
			want := scenario.err
			if want == nil {
				want = io.ErrShortWrite
			}
			if _, err := r.flush(false); !errors.Is(err, want) || p.presentedInput.Load() != nil {
				t.Fatalf("failed frame published or lost its error: %v", err)
			}
			if actual := p.bindCapturedInput(before, KeyPressMsg(Key{Code: 'y'})); actual != "R1" {
				t.Fatalf("immutable prior input changed meaning: %v", actual)
			}
		})
	}
}

type presentedTestKey struct {
	offer int
	text  string
}

type presentedTestModel struct{ reported chan<- presentedTestKey }

func (m presentedTestModel) Init() Cmd  { return nil }
func (m presentedTestModel) View() View { return NewView("") }
func (m presentedTestModel) Update(msg Msg) (Model, Cmd) {
	if key, ok := msg.(presentedTestKey); ok {
		m.reported <- key
	}
	return m, nil
}

func assertPresentedTestKey(t *testing.T, got <-chan presentedTestKey, want presentedTestKey) {
	t.Helper()
	select {
	case actual := <-got:
		if actual != want {
			t.Fatalf("key = %+v, want %+v", actual, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("did not receive key %+v", want)
	}
}

type presentedTestWriter struct {
	duringWrite func()
	partial     bool
	err         error
}

func (w *presentedTestWriter) Write(p []byte) (int, error) {
	if w.duringWrite != nil {
		w.duringWrite()
	}
	if w.partial {
		return len(p) / 2, w.err
	}
	return len(p), nil
}
