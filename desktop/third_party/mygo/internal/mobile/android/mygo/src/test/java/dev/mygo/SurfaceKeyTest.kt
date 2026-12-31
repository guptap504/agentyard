package dev.mygo

import android.view.KeyEvent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class SurfaceKeyTest {
    @Test fun numpadEnterMapsToEnterAndDropsFallbackDuplicate() {
        assertEquals("Enter", SurfaceWindow.keyName(KeyEvent.KEYCODE_NUMPAD_ENTER, 0, '\n'.code))
        assertEquals("Enter", SurfaceWindow.keyName(KeyEvent.KEYCODE_ENTER, 0, '\n'.code))
        assertNull(SurfaceWindow.keyName(KeyEvent.KEYCODE_ENTER, KeyEvent.FLAG_FALLBACK, '\n'.code))
    }

    @Test fun dpadCenterStillMapsToEnterIncludingFallback() {
        assertEquals("Enter", SurfaceWindow.keyName(KeyEvent.KEYCODE_DPAD_CENTER, 0, 0))
        assertEquals("Enter", SurfaceWindow.keyName(KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.FLAG_FALLBACK, 0))
    }

    @Test fun functionModifierAndCharKeys() {
        assertEquals("F1", SurfaceWindow.keyName(KeyEvent.KEYCODE_F1, 0, 0))
        assertEquals("F12", SurfaceWindow.keyName(KeyEvent.KEYCODE_F12, 0, 0))
        assertEquals("", SurfaceWindow.keyName(KeyEvent.KEYCODE_SHIFT_LEFT, 0, 0, isModifier = true))
        assertEquals("+", SurfaceWindow.keyName(KeyEvent.KEYCODE_NUMPAD_ADD, 0, '+'.code))
        assertNull(SurfaceWindow.keyName(KeyEvent.KEYCODE_UNKNOWN, 0, 0))
    }
}
