package contribsync

// Ready wraps a process's on-up callback so contribution reconciliation runs only after the runtime is published and
// still the current instance. base is the manifest callback; replay reconciles the contributions registered while the
// initialize-to-attach window had no live session. Either may be nil.
func Ready(published <-chan struct{}, current func() bool, base, replay func()) func() {
	return func() {
		<-published
		if !current() {
			return
		}
		if base != nil {
			base()
		}
		if replay != nil {
			replay()
		}
	}
}
