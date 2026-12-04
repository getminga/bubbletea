package tea

import (
	"sync/atomic"

	uv "github.com/charmbracelet/ultraviolet"
)

// KeyBinding converts a terminal key press using the immutable context of the view that was presented at input acquisition. Reuse the same binding while that context is unchanged.
type KeyBinding struct {
	bind func(KeyPressMsg) Msg
}

// NewKeyBinding creates a binding for View.KeyBinding. Returning nil from bind consumes that key. Pass nil to disable the binding.
func NewKeyBinding(bind func(KeyPressMsg) Msg) *KeyBinding {
	if bind == nil {
		return nil
	}
	return &KeyBinding{bind: bind}
}

// WithPresentedInput captures View.KeyBinding and View.OnMouse at terminal input acquisition, before decoding or dispatch. It uses those bindings for key presses and clicks; other events keep their normal routing. An input with unresolved presentation context is consumed. This protects ordering inside the program, not the emulator's display or input queue.
func WithPresentedInput() ProgramOption {
	return func(p *Program) {
		p.presentedInput = new(atomic.Pointer[uv.InputCapture])
	}
}

func bindCapturedKey(capture *uv.InputCapture, key KeyPressMsg) Msg {
	if capture == nil {
		return nil
	}
	var binding *KeyBinding
	switch current := capture.Value.(type) {
	case *View:
		binding = current.KeyBinding
	case *KeyBinding:
		binding = current
	}
	if binding != nil {
		return binding.bind(key)
	}
	return key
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
