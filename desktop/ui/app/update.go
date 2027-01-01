package app

// NextUpdate is the step that an update of this app is at, as the words of a
// button or menu, and what it does: look for one, install the one found, or
// start the app again.
func (a *App) NextUpdate() (text string, do func()) {
	u := a.Update.Get()
	switch {
	case u.Installed || a.Snap.Get().Relaunch:
		return "Restart to finish updating", func() {
			if a.MayQuit(a.Sys.Relaunch) {
				a.Sys.Relaunch()
			}
		}
	case u.Available != "":
		return "Update to agentyard " + u.Available + "…", a.Core.CheckForUpdates
	}
	return "Check for updates…", a.Core.CheckForUpdates
}
