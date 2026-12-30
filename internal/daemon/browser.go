package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/guptap504/agentyard/internal/browsercheck"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/versions"
)

// browserRoom is the disk space that installing the browser needs: up to 320
// MB to download, 450 unpacked.
const browserRoom = disk.GB

var errNoBrowserYet = errors.New("the browser isn't installed on this machine: opening its first page does that")

// InstallBrowser gets the browser pane's engine onto this machine, checked,
// unless it's there (control.BrowserInstaller). Only this machine's user can
// ask for it: no other host, and no agent.
func (d *Daemon) InstallBrowser(ctx context.Context, sink progress.Sink) error {
	if !setup.BrowserSupported() {
		return setup.ErrNoBrowser
	}
	if d.versions == nil {
		return errors.New("agentyard isn't set up on this machine yet")
	}
	return d.getBrowser(ctx, progress.NewReporter(sink, "setup", progress.OpSetup, nil))
}

// getBrowser has the version of the browser in use be here, or for a first
// install the newest that works.
func (d *Daemon) getBrowser(ctx context.Context, rep *progress.Reporter) error {
	if !d.browser.TryLock() {
		rep.Start(setup.StepBrowser, "waiting: it's being installed already", nil)
		d.browser.Lock()
	}
	defer d.browser.Unlock()
	if _, v, ok := setup.BrowserInstalled(d.o.Dir); ok && v == setup.BrowserInUse() {
		return nil
	}
	program, err := browsercheck.Program()
	if err != nil {
		return err
	}
	if err := browsercheck.Able(ctx, program); err != nil {
		return err
	}
	if free, err := disk.Free(d.o.Dir); err == nil && free < browserRoom {
		return fmt.Errorf("the browser needs %s of free disk space, and there's %s", disk.Human(browserRoom), disk.Human(free))
	}
	err = d.versions.Get(ctx, setup.Browser, rep)
	if err != nil { // what didn't work isn't kept
		setup.RemoveBrowsers(context.WithoutCancel(ctx), setup.Options{Home: d.o.Dir}, nil)
	}
	return err
}

// dropBrowser removes the browser's engine. The user's pages, and what they
// keep, aren't with it and stay.
func (d *Daemon) dropBrowser(ctx context.Context, so setup.Options) error {
	if !d.browser.TryLock() {
		return errors.New("the browser is being installed: try again once that's done")
	}
	defer d.browser.Unlock()
	return setup.DropBrowser(ctx, so)
}

// getAdBlocker has the version of the ad blocker in use be here, or for a
// first install the newest that works.
func (d *Daemon) getAdBlocker(ctx context.Context, rep *progress.Reporter) error {
	d.adBlocker.Lock()
	defer d.adBlocker.Unlock()
	if _, v, ok := setup.AdBlockerInstalled(d.o.Dir); ok && v == setup.AdBlockerInUse() {
		return nil
	}
	if _, _, ok := setup.BrowserInstalled(d.o.Dir); !ok {
		return errNoBrowserYet // which tries it
	}
	err := d.versions.Get(ctx, setup.AdBlocker, rep)
	if err != nil { // what didn't work isn't kept
		setup.RemoveAdBlockers(context.WithoutCancel(ctx), setup.Options{Home: d.o.Dir}, nil)
	}
	return err
}

// keepAdBlocker is keepBrowser for the ad blocker.
func (d *Daemon) keepAdBlocker(ctx context.Context) {
	if _, v, ok := setup.AdBlockerInstalled(d.o.Dir); !ok || v == setup.AdBlockerInUse() {
		return
	}
	if err := d.getAdBlocker(ctx, nil); err != nil && ctx.Err() == nil {
		d.log.Warn("couldn't get the ad blocker's version in use: the browser goes on with another one that's here", "version", setup.AdBlockerInUse(), "error", err)
	}
}

// notTheirs is mi for another host: this machine's browser is for whoever
// sits at it, so nobody else installs or removes it.
func notTheirs(mi control.MachineInfo) control.MachineInfo {
	mi.Available = slices.DeleteFunc(mi.Available, func(s versions.Status) bool { return ofBrowser(s.Harness) })
	for i := range mi.Versions {
		if ofBrowser(mi.Versions[i].Harness) {
			mi.Versions[i].Removable = false
		}
	}
	return mi
}

func ofBrowser(name string) bool { return name == setup.Browser || name == setup.AdBlocker }

var errNotYourBrowser = errors.New("a machine's browser is installed and removed in its own agentyard app")

// keepBrowser gets the version of an installed browser that the user chose,
// if that one isn't here any more.
func (d *Daemon) keepBrowser(ctx context.Context) {
	if _, v, ok := setup.BrowserInstalled(d.o.Dir); !ok || v == setup.BrowserInUse() {
		return
	}
	if err := d.getBrowser(ctx, nil); err != nil && ctx.Err() == nil {
		d.log.Warn("couldn't get the browser's version in use: it goes on with another one that's here", "version", setup.BrowserInUse(), "error", err)
	}
}

var _ control.BrowserInstaller = (*Daemon)(nil)
