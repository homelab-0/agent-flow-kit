package localengine

// signalOwned stops p only while it is still the process AFK started.
// On Linux the signal goes through a pidfd opened before the identity
// check, so a pid reused between the check and the signal can't be hit;
// elsewhere the check comes right before the signal. A process that is
// no longer AFK's is left alone and counts as gone.
func signalOwned(p Proc, kill bool) error {
	if done, err := pidfdSignal(p, kill); done {
		return err
	}
	if !processAlive(p) {
		return nil
	}
	return signalProcess(p.PID, kill)
}
