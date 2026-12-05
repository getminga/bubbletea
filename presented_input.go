package tea

import (
	"sync/atomic"

	uv "github.com/charmbracelet/ultraviolet"
)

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

// WithPresentedInput captures View.InputBinding and View.OnMouse at acquisition, before decoding or dispatch. A bracketed paste with a bound callback belongs to the view where the paste started. Unbound paste follows ordinary routing unless the current view has a paste binding; it cannot be promoted into a bound input. This protects process-local ordering, not the terminal emulator's display or input queue.
func WithPresentedInput() ProgramOption {
	return func(p *Program) {
		p.presentedInput = new(atomic.Pointer[uv.InputCapture])
	}
}

func (p *Program) bindCapturedInput(capture *uv.InputCapture, msg Msg) Msg {
	if capture == nil {
		return nil
	}
	var binding *InputBinding
	switch current := capture.Value.(type) {
	case *View:
		binding = current.InputBinding
	case *InputBinding:
		binding = current
	}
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

func clickCapturedView(capture *uv.InputCapture, click MouseClickMsg) (Cmd, bool) {
	if capture == nil {
		return nil, false
	}
	view, ok := capture.Value.(*View)
	if !ok {
		return nil, false
	}
	if view.OnMouse == nil {
		return nil, true
	}
	return view.OnMouse(click), true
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
