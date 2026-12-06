package tea

import (
	"bytes"
	"io"
	"reflect"
	"testing"
	"testing/synctest"
	"time"

	uv "github.com/charmbracelet/ultraviolet"
)

func TestInputScopeRevocation(t *testing.T) {
	var s InputScope
	if s.Revoked() || !s.Revoke() || !s.Revoked() || s.Revoke() {
		t.Fatal("scope must start live and revoke only once")
	}
	var unscoped *InputScope
	if unscoped.Revoked() || unscoped.Revoke() {
		t.Fatal("nil scope must remain unscoped")
	}
}

// Feed explicit acquisition wrappers at the dispatcher boundary. The decoder is responsible for assigning the capture, including retaining it across a bracketed paste.
func capturedEvents(capture *uv.InputCapture, events ...Msg) []Msg {
	wrapped := make([]Msg, 0, len(events))
	for _, event := range events {
		wrapped = append(wrapped, uv.CapturedInput{Capture: capture, Event: event})
	}
	return wrapped
}

var (
	scopeClick   = uv.MouseClickEvent{X: 3, Y: 1, Button: MouseLeft}
	scopeWheel   = uv.MouseWheelEvent{X: 3, Y: 1, Button: MouseWheelUp}
	scopeMotion  = uv.MouseMotionEvent{X: 3, Y: 1, Button: MouseLeft}
	scopeRelease = uv.MouseReleaseEvent{X: 3, Y: 1, Button: MouseLeft}
	scopeKey     = uv.KeyPressEvent{Code: 'x'}
)

func normalizeScopeKey(msg Msg) Msg {
	if key, ok := msg.(KeyPressMsg); ok && key.Code == 'x' {
		return MouseClickMsg(scopeClick)
	}
	return msg
}

func TestPresentedInputScopeRevokesHeldInput(t *testing.T) {
	h := newScopeTest(t, normalizeScopeKey)
	a, b := NewView("same cells"), NewView("same cells")
	a.InputScope, b.InputScope = new(InputScope), new(InputScope)
	var aMouse, bMouse []Msg
	a.OnMouse = func(msg MouseMsg) Cmd { aMouse = append(aMouse, msg); return nil }
	b.OnMouse = func(msg MouseMsg) Cmd { bMouse = append(bMouse, msg); return nil }
	old := h.publish(a, true)
	// In particular the paste opener acquired A, even if its content and end arrive under B.
	h.dispatch(capturedEvents(old, uv.PasteStartEvent{})...)
	h.assertMessages([]Msg{PasteStartMsg{}}, []Msg{PasteStartMsg{}})
	held := capturedEvents(old, scopeWheel, scopeMotion, scopeRelease, scopeClick, scopeKey, uv.KeyReleaseEvent{Code: 'x'}, uv.PasteEvent{Content: "old"}, uv.PasteEndEvent{})
	a.InputScope.Revoke()
	fresh := h.publish(b, false)
	h.dispatch(held...)
	h.assertMessages(nil, nil)
	if len(aMouse)+len(bMouse) != 0 {
		t.Fatalf("revoked input reached a mouse handler: A=%v B=%v", aMouse, bMouse)
	}

	h.dispatch(capturedEvents(fresh, scopeWheel, scopeMotion, scopeRelease, scopeClick, scopeKey)...)
	want := []Msg{MouseWheelMsg(scopeWheel), MouseMotionMsg(scopeMotion), MouseReleaseMsg(scopeRelease), MouseClickMsg(scopeClick), MouseClickMsg(scopeClick)}
	h.assertMessages([]Msg{want[0], want[1], want[2], want[3], KeyPressMsg(scopeKey)}, want)
	if len(aMouse) != 0 || !reflect.DeepEqual(bMouse, want) {
		t.Fatalf("fresh input reached the wrong handler: A=%v B=%v", aMouse, bMouse)
	}

	// A paused view is explicitly revoked, rather than unscoped.
	b.InputScope.Revoke()
	h.dispatch(capturedEvents(fresh, scopeKey, scopeWheel)...)
	h.assertMessages(nil, nil)
}

func TestPresentedInputScopeKeepsAcquiredMouseGeometry(t *testing.T) {
	h := newScopeTest(t, normalizeScopeKey)
	a, b := NewView("first target"), NewView("different target")
	a.InputScope, b.InputScope = new(InputScope), new(InputScope)
	var aMouse, bMouse []Msg
	a.OnMouse = func(msg MouseMsg) Cmd { aMouse = append(aMouse, msg); return nil }
	b.OnMouse = func(msg MouseMsg) Cmd { bMouse = append(bMouse, msg); return nil }
	old := h.publish(a, true)
	h.publish(b, true)
	h.dispatch(capturedEvents(old, scopeWheel, scopeMotion, scopeRelease, scopeClick, scopeKey)...)
	want := []Msg{MouseWheelMsg(scopeWheel), MouseMotionMsg(scopeMotion), MouseReleaseMsg(scopeRelease), MouseClickMsg(scopeClick), MouseClickMsg(scopeClick)}
	h.assertMessages([]Msg{want[0], want[1], want[2], want[3], KeyPressMsg(scopeKey)}, want)
	if !reflect.DeepEqual(aMouse, want) || len(bMouse) != 0 {
		t.Fatalf("held input used the latest geometry: A=%v B=%v", aMouse, bMouse)
	}
}

func TestPresentedInputScopeOrdinaryAndUnresolvedInput(t *testing.T) {
	h := newScopeTest(t, nil)
	view := NewView("ordinary")
	view.InputScope = new(InputScope)
	capture := h.publish(view, true)
	press, release := uv.KeyPressEvent{Code: 'a'}, uv.KeyReleaseEvent{Code: 'a'}
	paste := uv.PasteEvent{Content: "text"}
	h.dispatch(append(capturedEvents(capture, press, release, uv.PasteStartEvent{}, paste, uv.PasteEndEvent{}), uv.FocusEvent{})...)
	ordinary := []Msg{KeyPressMsg(press), KeyReleaseMsg(release), PasteStartMsg{}, PasteMsg(paste), PasteEndMsg{}, FocusMsg{}}
	h.assertMessages(ordinary, ordinary)

	// A missing or unrecognized capture may not be promoted to the current view.
	for _, unresolved := range []*uv.InputCapture{nil, {}, {Value: "unknown"}} {
		h.dispatch(capturedEvents(unresolved, press, release, scopeClick, scopeMotion, scopeWheel, scopeRelease, uv.PasteStartEvent{}, paste, uv.PasteEndEvent{})...)
		h.assertMessages(nil, nil)
	}
	view.InputScope.Revoke()
	// Unwrapped messages keep the ordinary route, including terminal control reports and program messages.
	h.dispatch(press, PasteMsg(paste), uv.BlurEvent{}, "program message")
	ordinary = []Msg{KeyPressMsg(press), PasteMsg(paste), BlurMsg{}, "program message"}
	h.assertMessages(ordinary, ordinary)
}

func TestPresentedInputScopePreservesBinding(t *testing.T) {
	for _, scoped := range []bool{false, true} {
		name := "unscoped"
		if scoped {
			name = "scoped"
		}
		t.Run(name, func(t *testing.T) {
			h := newScopeTest(t, nil)
			a, b := NewView("bound"), NewView("bound")
			if scoped {
				a.InputScope = new(InputScope)
				b.InputScope = a.InputScope
			}
			a.InputBinding = NewInputBinding(func(k KeyPressMsg) Msg { return "A key: " + k.String() }, func(p PasteMsg) Msg { return "A paste: " + p.Content })
			b.InputBinding = NewInputBinding(func(k KeyPressMsg) Msg { return "B key: " + k.String() }, func(p PasteMsg) Msg { return "B paste: " + p.Content })
			old := h.publish(a, true)
			h.dispatch(capturedEvents(old, uv.PasteStartEvent{})...)
			h.assertMessages([]Msg{PasteStartMsg{}}, []Msg{PasteStartMsg{}})
			fresh := h.publish(b, false)
			paste := uv.PasteEvent{Content: "text"}
			h.dispatch(capturedEvents(old, scopeKey, paste, uv.PasteEndEvent{})...)
			h.assertMessages([]Msg{KeyPressMsg(scopeKey), PasteMsg(paste), PasteEndMsg{}}, []Msg{"A key: x", "A paste: text", PasteEndMsg{}})
			h.dispatch(capturedEvents(fresh, scopeKey, paste)...)
			h.assertMessages([]Msg{KeyPressMsg(scopeKey), PasteMsg(paste)}, []Msg{"B key: x", "B paste: text"})
			if scoped {
				a.InputScope.Revoke()
				h.dispatch(capturedEvents(old, scopeKey, paste)...)
				h.assertMessages(nil, nil)
			}
		})
	}
}

func TestPresentedInputScopeRevokedDuringFilter(t *testing.T) {
	view := NewView("target")
	view.InputScope = new(InputScope)
	view.OnMouse = func(MouseMsg) Cmd {
		t.Error("revoked input reached the mouse handler")
		return nil
	}
	h := newScopeTest(t, func(msg Msg) Msg {
		view.InputScope.Revoke()
		return normalizeScopeKey(msg)
	})
	capture := h.publish(view, true)
	h.dispatch(capturedEvents(capture, scopeKey)...)
	h.assertMessages([]Msg{KeyPressMsg(scopeKey)}, nil)
}

func TestPresentedInputScopeRevokedDuringMouseHandler(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newScopeTest(t, nil)
		view := NewView("target")
		view.InputScope = new(InputScope)
		var handled, ran bool
		view.OnMouse = func(MouseMsg) Cmd {
			handled = true
			view.InputScope.Revoke()
			return func() Msg {
				ran = true
				return "unexpected mouse result"
			}
		}
		capture := h.publish(view, true)
		h.dispatch(capturedEvents(capture, scopeClick)...)
		synctest.Wait()
		h.assertMessages([]Msg{MouseClickMsg(scopeClick)}, nil)
		if !handled || ran || len(h.p.msgs) != 0 {
			t.Fatalf("handler=%v command=%v pending messages=%d", handled, ran, len(h.p.msgs))
		}
	})
}

func TestPresentedInputScopeCompositeMouseResults(t *testing.T) {
	for _, composite := range []struct {
		name string
		msg  func(Cmd) Msg
	}{
		{"batch", func(child Cmd) Msg { return BatchMsg{child} }},
		{"sequence", func(child Cmd) Msg { return sequenceMsg{child} }},
		{"batch in sequence", func(child Cmd) Msg { return sequenceMsg{func() Msg { return BatchMsg{child} }} }},
		{"sequence in batch", func(child Cmd) Msg { return BatchMsg{func() Msg { return sequenceMsg{child} }} }},
	} {
		for _, timing := range []string{"live", "before child return", "after child return"} {
			t.Run(composite.name+"/"+timing, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					h := newScopeTest(t, nil)
					a, b := NewView("same cells"), NewView("same cells")
					a.InputScope, b.InputScope = new(InputScope), new(InputScope)
					started, resume := make(chan struct{}), make(chan struct{})
					a.OnMouse = func(MouseMsg) Cmd {
						return func() Msg {
							return composite.msg(func() Msg {
								close(started)
								<-resume
								return "child result"
							})
						}
					}
					old := h.publish(a, true)
					h.dispatch(capturedEvents(old, scopeClick)...)
					h.assertMessages([]Msg{MouseClickMsg(scopeClick)}, []Msg{MouseClickMsg(scopeClick)})
					synctest.Wait()
					parent := <-h.p.msgs
					h.dispatch(parent)
					synctest.Wait()
					select {
					case <-started:
					default:
						close(resume)
						t.Fatal("composite child did not start")
					}
					if len(h.filtered) != 1 || len(h.model.msgs) != 0 {
						close(resume)
						t.Fatal("composite did not expand through the dispatcher")
					}
					h.filtered = nil
					if timing == "before child return" {
						a.InputScope.Revoke()
						h.publish(b, false)
					}
					close(resume)
					synctest.Wait()
					result := <-h.p.msgs
					if timing == "after child return" {
						a.InputScope.Revoke()
						h.publish(b, false)
					}
					h.dispatch(result)
					if timing == "live" {
						h.assertMessages([]Msg{"child result"}, []Msg{"child result"})
					} else {
						h.assertMessages(nil, nil)
					}
				})
			})
		}
	}
}

func TestPresentedInputScopeDropsMouseCommandResult(t *testing.T) {
	for _, timing := range []string{"live", "before return", "after return"} {
		t.Run(timing, func(t *testing.T) {
			h := newScopeTest(t, nil)
			a, b := NewView("same cells"), NewView("same cells")
			a.InputScope, b.InputScope = new(InputScope), new(InputScope)
			started, resume := make(chan struct{}), make(chan struct{})
			a.OnMouse = func(MouseMsg) Cmd {
				return func() Msg {
					close(started)
					<-resume
					return "mouse result"
				}
			}
			capture := h.publish(a, true)
			h.dispatch(capturedEvents(capture, scopeClick)...)
			h.assertMessages([]Msg{MouseClickMsg(scopeClick)}, []Msg{MouseClickMsg(scopeClick)})
			select {
			case <-started:
			case <-time.After(time.Second):
				close(resume)
				t.Fatal("mouse command did not start")
			}
			if timing == "before return" {
				a.InputScope.Revoke()
				h.publish(b, false)
			}
			close(resume)
			var result Msg
			select {
			case result = <-h.p.msgs:
			case <-time.After(time.Second):
				t.Fatal("mouse command did not return its message")
			}
			if timing == "after return" {
				a.InputScope.Revoke()
				h.publish(b, false)
			}
			h.dispatch(result)
			if timing == "live" {
				h.assertMessages([]Msg{"mouse result"}, []Msg{"mouse result"})
			} else {
				h.assertMessages(nil, nil)
			}
		})
	}
}

func TestPresentedInputScopeMidWrite(t *testing.T) {
	for _, scenario := range []string{"same scope", "new scope", "failed new scope"} {
		t.Run(scenario, func(t *testing.T) {
			h := newScopeTest(t, normalizeScopeKey)
			w := &presentedTestWriter{}
			h.r.w = w
			a, b := NewView("first"), NewView("second")
			a.InputScope = new(InputScope)
			b.InputScope = a.InputScope
			binding := NewInputBinding(func(k KeyPressMsg) Msg { return k }, nil)
			a.InputBinding, b.InputBinding = binding, binding
			if scenario != "same scope" {
				b.InputScope = new(InputScope)
			}
			h.publish(a, true)
			var during *uv.InputCapture
			w.duringWrite = func() { during = h.p.presentedInput.Load() }
			if scenario == "failed new scope" {
				w.partial = true
				w.err = io.ErrClosedPipe
				h.r.render(b)
				if _, err := h.r.flush(false); err == nil || h.p.presentedInput.Load() != nil {
					t.Fatalf("failed write published input: %v", err)
				}
			} else {
				h.publish(b, true)
			}
			key := uv.KeyPressEvent{Code: 'k'}
			h.dispatch(capturedEvents(during, scopeClick, scopeWheel, scopeMotion, scopeRelease, scopeKey, key)...)
			if scenario == "same scope" {
				// The original mouse events do not even reach the filter, and a key normalized to a click has no geometry either.
				h.assertMessages([]Msg{KeyPressMsg(scopeKey), KeyPressMsg(key)}, []Msg{KeyPressMsg(key)})
				b.InputScope.Revoke()
				h.dispatch(capturedEvents(during, key)...)
				h.assertMessages(nil, nil)
			} else {
				if during != nil {
					t.Fatal("a scope change retained input authority mid-write")
				}
				h.assertMessages(nil, nil)
			}
		})
	}
}

type scopeTestModel struct {
	view View
	msgs []Msg
}

func (m *scopeTestModel) Init() Cmd  { return nil }
func (m *scopeTestModel) View() View { return m.view }
func (m *scopeTestModel) Update(msg Msg) (Model, Cmd) {
	m.msgs = append(m.msgs, msg)
	return m, nil
}

type scopeTest struct {
	t        *testing.T
	p        *Program
	r        *cursedRenderer
	model    *scopeTestModel
	filtered []Msg
	out      bytes.Buffer
}

func newScopeTest(t *testing.T, filter func(Msg) Msg) *scopeTest {
	h := &scopeTest{t: t, model: &scopeTestModel{}}
	h.p = NewProgram(h.model, WithPresentedInput(), WithFilter(func(_ Model, msg Msg) Msg {
		if _, quit := msg.(QuitMsg); quit {
			return msg
		}
		h.filtered = append(h.filtered, msg)
		if filter != nil {
			return filter(msg)
		}
		return msg
	}))
	h.p.msgs = make(chan Msg, 32)
	h.r = newCursedRenderer(&h.out, nil, 20, 5)
	h.r.presentedInput = h.p.presentedInput
	h.p.renderer = h.r
	t.Cleanup(h.p.cancel)
	return h
}

func (h *scopeTest) publish(view View, wantDraw bool) *uv.InputCapture {
	h.t.Helper()
	before := h.out.Len()
	h.model.view = view
	h.r.render(view)
	if drew, err := h.r.flush(false); err != nil || drew != wantDraw || !wantDraw && h.out.Len() != before {
		h.t.Fatalf("unexpected publication: drew=%v err=%v", drew, err)
	}
	capture := h.p.presentedInput.Load()
	if input := resolveCapturedInput(capture); input == nil || input.scope != view.InputScope || input.view == nil {
		h.t.Fatal("presented view did not publish its input context")
	}
	return capture
}

func (h *scopeTest) dispatch(events ...Msg) {
	h.t.Helper()
	for _, event := range events {
		h.p.msgs <- event
	}
	h.p.msgs <- Quit()
	if _, err := h.p.eventLoop(h.model, make(chan Cmd, len(events))); err != nil {
		h.t.Fatal(err)
	}
}

func (h *scopeTest) assertMessages(filtered, updated []Msg) {
	h.t.Helper()
	if !reflect.DeepEqual(h.filtered, filtered) || !reflect.DeepEqual(h.model.msgs, updated) {
		h.t.Fatalf("filter = %#v, model = %#v; want filter = %#v, model = %#v", h.filtered, h.model.msgs, filtered, updated)
	}
	h.filtered, h.model.msgs = nil, nil
}
