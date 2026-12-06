package tea

import (
	"sync/atomic"

	uv "github.com/charmbracelet/ultraviolet"
)

// InputScope is a revocable lifetime for presented terminal input. Its zero value is live. Share it by pointer and do not copy it after first use. Revocation is permanent; use a new scope to resume input.
type InputScope struct {
	revoked atomic.Bool
}

// Revoke revokes the scope and reports whether it was live. A nil scope is unscoped and cannot be revoked.
func (s *InputScope) Revoke() bool {
	return s != nil && !s.revoked.Swap(true)
}

// Revoked reports whether the scope has been revoked. A nil scope is never revoked.
func (s *InputScope) Revoked() bool {
	return s != nil && s.revoked.Load()
}

// InputBinding converts terminal keys and bracketed paste using the immutable context of the view that was presented at acquisition. Reuse a binding while its context is unchanged.
type InputBinding struct {
	key   func(KeyPressMsg) Msg
	paste func(PasteMsg) Msg
}

// NewInputBinding creates a binding for View.InputBinding. A nil callback leaves that kind of input unchanged; a callback returning nil consumes the input.
func NewInputBinding(key func(KeyPressMsg) Msg, paste func(PasteMsg) Msg) *InputBinding {
	if key == nil && paste == nil {
		return nil
	}
	return &InputBinding{key: key, paste: paste}
}

// WithPresentedInput captures View.InputBinding, View.InputScope and View.OnMouse at acquisition, before decoding or dispatch. A bracketed paste belongs to the view where the paste started. Unbound paste follows ordinary routing unless the current view has a paste binding; it cannot be promoted into a bound input. This protects process-local ordering, not the terminal emulator's display or input queue.
func WithPresentedInput() ProgramOption {
	return func(p *Program) {
		p.presentedInput = new(atomic.Pointer[uv.InputCapture])
	}
}

// presentedViewInput is immutable after publication. A nil view means keyboard context is known but pointer geometry is not.
type presentedViewInput struct {
	uv.InputCapture
	binding *InputBinding
	scope   *InputScope
	view    *View
}

func (c *presentedViewInput) capture(view *View, geometry bool) *uv.InputCapture {
	c.binding = view.InputBinding
	c.scope = view.InputScope
	if geometry {
		c.view = view
	}
	c.Value = c
	return &c.InputCapture
}

func resolveCapturedInput(capture *uv.InputCapture) *presentedViewInput {
	if capture == nil {
		return nil
	}
	input, _ := capture.Value.(*presentedViewInput)
	return input
}

func (c *presentedViewInput) accepts(msg Msg) bool {
	if c == nil || c.scope.Revoked() {
		return false
	}
	switch msg.(type) {
	case MouseClickMsg, MouseReleaseMsg, MouseWheelMsg, MouseMotionMsg:
		return c.view != nil
	}
	return true
}

func (p *Program) bindCapturedInput(input *presentedViewInput, msg Msg) Msg {
	if !input.accepts(msg) {
		return nil
	}
	binding := input.binding
	switch input := msg.(type) {
	case KeyPressMsg:
		if binding != nil && binding.key != nil {
			return binding.key(input)
		}
	case PasteMsg:
		if binding != nil && binding.paste != nil {
			return binding.paste(input)
		}
		r, ok := p.renderer.(*cursedRenderer)
		if ok && !r.acceptsUnboundPaste() {
			return nil
		}
	}
	return msg
}

// scopedInputResult preserves the lifetime of a message returned asynchronously by a captured mouse handler or one of its composite commands.
type scopedInputResult struct {
	scope *InputScope
	msg   Msg
}

func (p *Program) sendMouseResult(cmd Cmd, scope *InputScope) {
	if scope.Revoked() {
		return
	}
	p.sendScopedInputResult(cmd(), scope)
}

func (p *Program) sendScopedInputResult(msg Msg, scope *InputScope) {
	if scope != nil {
		msg = scopedInputResult{scope: scope, msg: msg}
	}
	p.Send(msg)
}

func (p *Program) stopAfterPresentationFailure(err error) bool {
	if err == nil || p.presentedInput == nil {
		return false
	}
	p.presentedInput.Store(nil)
	select {
	case p.errs <- err:
	case <-p.ctx.Done():
	case <-p.rendererDone:
	}
	return true
}
