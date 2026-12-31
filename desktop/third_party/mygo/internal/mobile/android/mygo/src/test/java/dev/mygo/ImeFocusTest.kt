package dev.mygo

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class ImeFocusTest {
    private class Harness {
        var focused = true
        var windowFocus = true
        var attached = true
        var imeActive = true
        var showResult = true
        val log = ArrayList<String>()
        val posted = ArrayList<Runnable>()

        val ime = ImeFocus(
            isFocused = { focused },
            hasWindowFocus = { windowFocus },
            isAttached = { attached },
            isImeActive = { imeActive },
            requestFocus = {
                log.add("requestFocus")
                focused = true
            },
            restartInput = {
                log.add("restartInput")
                imeActive = true
            },
            showSoftInput = {
                log.add("showSoftInput")
                showResult
            },
            hideSoftInput = {
                log.add("hideSoftInput")
                imeActive = false
            },
            post = {
                log.add("post")
                posted.add(it)
            },
            removeCallbacks = { posted.remove(it) },
        )

        fun drainPosted() {
            while (posted.isNotEmpty()) {
                val r = posted.removeAt(0)
                r.run()
            }
        }
    }

    @Test fun focusedWindowShowsSynchronously() {
        val h = Harness()
        h.ime.show(restart = true)
        assertEquals(listOf("restartInput", "showSoftInput"), h.log)
        assertTrue(h.posted.isEmpty())
    }

    @Test fun retapWhenFocusedAndActiveSkipsRestart() {
        val h = Harness()
        h.ime.show(restart = false)
        assertEquals(listOf("showSoftInput"), h.log)
        assertTrue(h.posted.isEmpty())
    }

    @Test fun retapWhenFocusedButImeInactiveRestartsFirst() {
        val h = Harness()
        h.imeActive = false
        h.ime.show(restart = false)
        assertEquals(listOf("restartInput", "showSoftInput"), h.log)
        assertTrue(h.posted.isEmpty())
    }

    @Test fun unfocusedSurfaceRequestsFocusAndDefersImeOnTabSwitchOrRetap() {
        val h = Harness()
        h.focused = false
        h.imeActive = false
        h.ime.show(restart = false)
        // Synchronous call requests view focus and posts deferred IME open.
        assertEquals(listOf("requestFocus", "post"), h.log)
        assertEquals(1, h.posted.size)

        h.drainPosted()
        assertEquals(listOf("requestFocus", "post", "restartInput", "showSoftInput"), h.log)
    }

    @Test fun failedShowSoftInputRetriesOnceViaPost() {
        val h = Harness()
        h.showResult = false
        h.ime.show(restart = true)
        assertEquals(listOf("restartInput", "showSoftInput", "post"), h.log)

        h.showResult = true
        h.drainPosted()
        assertEquals(listOf("restartInput", "showSoftInput", "post", "showSoftInput"), h.log)
    }

    @Test fun missingWindowFocusDefersUntilWindowFocusArrives() {
        val h = Harness()
        h.windowFocus = false
        h.ime.show(restart = true)
        assertEquals(listOf("post"), h.log)

        // Running posted runnable before window focus does not call showSoftInput yet.
        h.drainPosted()
        assertEquals(listOf("post"), h.log)

        h.windowFocus = true
        h.ime.onWindowFocusChanged(true)
        h.drainPosted()
        assertEquals(listOf("post", "post", "restartInput", "showSoftInput"), h.log)

        // Later unrelated window focus events must not reopen the keyboard.
        h.log.clear()
        h.ime.onWindowFocusChanged(true)
        h.drainPosted()
        assertTrue(h.log.isEmpty())
    }

    @Test fun detachedViewWaitsUntilAttached() {
        val h = Harness()
        h.attached = false
        h.focused = false
        h.ime.show(restart = true)
        h.drainPosted()
        assertEquals(listOf("requestFocus", "post"), h.log)

        h.attached = true
        h.ime.onAttachedToWindow()
        h.drainPosted()
        assertEquals(listOf("requestFocus", "post", "post", "restartInput", "showSoftInput"), h.log)
    }

    @Test fun hideCancelsPendingDeferredShow() {
        val h = Harness()
        h.focused = false
        h.ime.show(restart = true)
        assertEquals(1, h.posted.size)

        h.ime.hide(wasActive = true)
        assertTrue(h.posted.isEmpty())
        h.drainPosted()
        assertEquals(listOf("requestFocus", "post", "hideSoftInput", "restartInput"), h.log)
    }

    @Test fun closeCancelsPendingDeferredShowWithoutHiding() {
        val h = Harness()
        h.focused = false
        h.ime.show(restart = true)
        h.ime.close()
        assertTrue(h.posted.isEmpty())
        h.ime.onWindowFocusChanged(true)
        assertTrue(h.posted.isEmpty())
    }
}
