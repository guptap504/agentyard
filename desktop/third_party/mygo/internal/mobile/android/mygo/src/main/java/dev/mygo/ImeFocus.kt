package dev.mygo

/**
 * Coordinates Android view focus, InputMethodManager.restartInput, and
 * showSoftInput for a SurfaceWindow. Keeping the sequencing here lets unit
 * tests verify tab switches, focus loss to BottomNavigationView, cancelled
 * opens, and deferred window focus without an emulator.
 */
internal class ImeFocus(
    private val isFocused: () -> Boolean,
    private val hasWindowFocus: () -> Boolean,
    private val isAttached: () -> Boolean,
    private val isImeActive: () -> Boolean,
    private val requestFocus: () -> Unit,
    private val restartInput: () -> Unit,
    private val showSoftInput: () -> Boolean,
    private val hideSoftInput: () -> Unit,
    private val post: (Runnable) -> Unit,
    private val removeCallbacks: (Runnable) -> Unit,
) {
    private var editing = false
    private var pendingShow = false
    private var pendingRestart = false

    private val deferredShow = Runnable { runDeferred() }

    fun show(restart: Boolean) {
        editing = true
        removeCallbacks(deferredShow)
        val wasFocused = isFocused()
        val needRestart = restart || !wasFocused || !isImeActive()
        pendingShow = true
        pendingRestart = pendingRestart || needRestart
        if (!wasFocused) {
            requestFocus()
            // View focus just changed (for example after switching tabs or
            // tapping BottomNavigationView): wait for the current pass to
            // settle so InputMethodManager on Android 11-15 sees the focused
            // view before restartInput and showSoftInput run.
            post(deferredShow)
            return
        }
        if (!hasWindowFocus()) {
            post(deferredShow)
            return
        }
        if (pendingRestart) {
            pendingRestart = false
            restartInput()
        }
        if (showSoftInput()) {
            pendingShow = false
        } else {
            post(deferredShow)
        }
    }

    fun hide(wasActive: Boolean) {
        editing = false
        pendingShow = false
        pendingRestart = false
        removeCallbacks(deferredShow)
        if (wasActive) {
            hideSoftInput()
            restartInput()
        }
    }

    fun onAttachedToWindow() {
        if (pendingShow && editing) {
            removeCallbacks(deferredShow)
            post(deferredShow)
        }
    }

    fun onWindowFocusChanged(hasFocus: Boolean) {
        if (hasFocus && pendingShow && editing) {
            removeCallbacks(deferredShow)
            post(deferredShow)
        }
    }

    fun close() {
        editing = false
        pendingShow = false
        pendingRestart = false
        removeCallbacks(deferredShow)
    }

    private fun runDeferred() {
        if (!editing) {
            pendingShow = false
            pendingRestart = false
            return
        }
        if (!isAttached()) return
        val wasFocused = isFocused()
        if (!wasFocused) requestFocus()
        val needRestart = pendingRestart || !wasFocused || !isImeActive()
        if (!hasWindowFocus()) {
            // Stay pending until onWindowFocusChanged(true) retries.
            pendingRestart = needRestart
            return
        }
        if (needRestart) {
            pendingRestart = false
            restartInput()
        }
        showSoftInput()
        // Once window focus is present and we have attempted to show the IME,
        // clear pendingShow so a declined IME (e.g. hardware keyboard) does
        // not unexpectedly reopen later on an unrelated window focus event.
        pendingShow = false
    }
}
