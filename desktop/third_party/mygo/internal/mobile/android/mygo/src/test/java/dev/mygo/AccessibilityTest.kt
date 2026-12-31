package dev.mygo

import android.view.View
import android.view.accessibility.AccessibilityEvent
import android.view.accessibility.AccessibilityNodeInfo
import androidx.core.view.accessibility.AccessibilityNodeInfoCompat
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class AccessibilityTest {
    private fun node(
        id: Long,
        parent: Long = 0L,
        role: Long = 2L,
        label: String = "",
        x: Double = 0.0,
        y: Double = 0.0,
        w: Double = 100.0,
        h: Double = 40.0,
        vx: Double = x,
        vy: Double = y,
        vw: Double = w,
        vh: Double = h,
        states: Long = 1L,
        actions: Long = 3L,
        order: Long = 0L,
        posInSet: Long = 0L,
        setSize: Long = 0L,
    ) = Node(id, parent, role, label, "", "", x, y, w, h, vx, vy, vw, vh, states, actions, order, posInSet, setSize)

    @Test fun hitTestPicksInnermostVisibleNode() {
        val group = node(id = 1, role = 30, label = "Controls", x = 0.0, y = 0.0, w = 300.0, h = 100.0)
        val first = node(id = 2, role = 2, label = "Play", x = 10.0, y = 10.0, w = 80.0, h = 40.0)
        val second = node(id = 3, role = 2, label = "Stop", x = 110.0, y = 10.0, w = 80.0, h = 40.0)
        val offscreen = node(id = 4, role = 2, label = "Hidden", x = 10.0, y = 10.0, w = 80.0, h = 40.0, states = 1024L)
        val nodes = listOf(group, first, second, offscreen)

        assertEquals(2, Node.hitTest(nodes, 50.0, 25.0))
        assertEquals(3, Node.hitTest(nodes, 150.0, 25.0))
        assertEquals(1, Node.hitTest(nodes, 250.0, 80.0))
        assertEquals(View.NO_ID, Node.hitTest(nodes, 350.0, 25.0))
        assertEquals(View.NO_ID, Node.hitTest(nodes, -1.0, 25.0))
    }

    @Test fun hitTestSkipsEmptyNodes() {
        val empty = node(id = 5, x = 10.0, y = 10.0, w = 0.0, h = 40.0)
        assertEquals(View.NO_ID, Node.hitTest(listOf(empty), 10.0, 20.0))
    }

    @Test fun actionNamesMapAndroidActionsToGo() {
        assertEquals("press", Node.actionName(AccessibilityNodeInfo.ACTION_CLICK))
        assertEquals("longPress", Node.actionName(AccessibilityNodeInfo.ACTION_LONG_CLICK))
        assertEquals("focus", Node.actionName(AccessibilityNodeInfo.ACTION_FOCUS))
        assertEquals("increment", Node.actionName(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD))
        assertEquals("decrement", Node.actionName(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD))
        assertEquals("scrollIntoView", Node.actionName(Node.ACTION_SHOW_ON_SCREEN_ID))
        assertEquals("scrollUp", Node.actionName(Node.ACTION_SCROLL_UP_ID))
        assertEquals("scrollDown", Node.actionName(Node.ACTION_SCROLL_DOWN_ID))
        assertEquals("scrollLeft", Node.actionName(Node.ACTION_SCROLL_LEFT_ID))
        assertEquals("scrollRight", Node.actionName(Node.ACTION_SCROLL_RIGHT_ID))
        assertEquals("expand", Node.actionName(AccessibilityNodeInfo.ACTION_EXPAND))
        assertEquals("collapse", Node.actionName(AccessibilityNodeInfo.ACTION_COLLAPSE))
        assertNull(Node.actionName(AccessibilityNodeInfo.ACTION_COPY))
    }

    @Test fun scrollableNodeActionNamesDistinguishSlidersFromScrollContainers() {
        val slider = node(id = 1, role = 7, actions = Node.FLAG_INCREMENT or Node.FLAG_DECREMENT)
        assertFalse(slider.isScrollable)
        assertEquals("increment", slider.actionName(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD))
        assertEquals("decrement", slider.actionName(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD))

        val list = node(id = 2, role = 11, actions = Node.FLAG_SCROLL_UP or Node.FLAG_SCROLL_DOWN)
        assertTrue(list.isScrollable)
        assertEquals("scrollDown", list.actionName(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD))
        assertEquals("scrollUp", list.actionName(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD))
        assertEquals("scrollDown", list.actionName(Node.ACTION_SCROLL_DOWN_ID))
        assertEquals("scrollUp", list.actionName(Node.ACTION_SCROLL_UP_ID))

        val hscroll = node(id = 3, role = 12, actions = Node.FLAG_SCROLL_LEFT or Node.FLAG_SCROLL_RIGHT)
        assertTrue(hscroll.isScrollable)
        assertEquals("scrollRight", hscroll.actionName(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD))
        assertEquals("scrollLeft", hscroll.actionName(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD))

        val atTop = node(id = 4, role = 11, actions = Node.FLAG_SCROLL_DOWN)
        assertTrue(atTop.isScrollable)
        assertEquals("scrollDown", atTop.actionName(AccessibilityNodeInfo.ACTION_SCROLL_FORWARD))
        assertNull(atTop.actionName(AccessibilityNodeInfo.ACTION_SCROLL_BACKWARD))
    }

    @Test fun collectionInfoAndItemInfo() {
        val list = node(id = 1, role = 11, states = Node.STATE_SELECTABLE, actions = Node.FLAG_SCROLL_DOWN, setSize = 40)
        val row = node(id = 2, parent = 1, role = 27, label = "Row 3", states = 16L, posInSet = 3, setSize = 40)
        assertEquals(
            CollectionSpec(40, 1, false, AccessibilityNodeInfoCompat.CollectionInfoCompat.SELECTION_MODE_SINGLE),
            list.collectionInfo(listOf(row)),
        )
        assertEquals(
            CollectionItemSpec(rowIndex = 2, rowSpan = 1, columnIndex = 0, columnSpan = 1, heading = false, selected = true),
            row.collectionItemInfo(list),
        )

        val tabs = node(id = 10, role = 17, states = Node.STATE_SELECTABLE)
        val tab = node(id = 11, parent = 10, role = 18, label = "Library", posInSet = 2, setSize = 4)
        assertEquals(
            CollectionSpec(1, 4, false, AccessibilityNodeInfoCompat.CollectionInfoCompat.SELECTION_MODE_SINGLE),
            tabs.collectionInfo(listOf(tab)),
        )
        assertEquals(
            CollectionItemSpec(rowIndex = 0, rowSpan = 1, columnIndex = 1, columnSpan = 1, heading = false, selected = false),
            tab.collectionItemInfo(tabs),
        )

        val tree = node(id = 20, role = 25, states = Node.STATE_MULTISELECTABLE, setSize = 12)
        assertEquals(
            CollectionSpec(12, 1, true, AccessibilityNodeInfoCompat.CollectionInfoCompat.SELECTION_MODE_MULTIPLE),
            tree.collectionInfo(emptyList()),
        )

        // Plain button has neither collection nor collection-item info.
        val btn = node(id = 30, role = 2, label = "OK")
        assertNull(btn.collectionInfo(emptyList()))
        assertNull(btn.collectionItemInfo(list))
    }

    @Test fun hitTestSkipsStructuralScrollContainersWithChildren() {
        val list = node(id = 1, role = 11, x = 0.0, y = 0.0, w = 360.0, h = 400.0, actions = Node.FLAG_SCROLL_DOWN, setSize = 20, order = 0)
        val row = node(id = 2, parent = 1, role = 27, label = "Row 1", x = 0.0, y = 0.0, w = 360.0, h = 48.0, posInSet = 1, setSize = 20, order = 1)
        val nodes = listOf(list, row)

        assertEquals(2, Node.hitTest(nodes, 40.0, 24.0))
        // Empty space inside the list container below its rows does not hit the container.
        assertEquals(View.NO_ID, Node.hitTest(nodes, 40.0, 200.0))
    }

    @Test fun classNamesMatchRoles() {
        assertEquals("android.widget.TextView", node(id = 1, role = 1).className)
        assertEquals("android.widget.Button", node(id = 2, role = 2).className)
        assertEquals("android.widget.Button", node(id = 3, role = 16).className)
        assertEquals("android.widget.Button", node(id = 4, role = 28).className)
        assertEquals("android.widget.Button", node(id = 5, role = 33).className)
        assertEquals("android.widget.CheckBox", node(id = 6, role = 4).className)
        assertEquals("android.widget.CheckBox", node(id = 7, role = 41).className)
        assertEquals("android.widget.RadioButton", node(id = 8, role = 5).className)
        assertEquals("android.widget.RadioButton", node(id = 9, role = 42).className)
        assertEquals("android.widget.EditText", node(id = 10, role = 9).className)
        assertEquals("android.widget.ListView", node(id = 11, role = 11).className)
        assertEquals("android.widget.ScrollView", node(id = 12, role = 12, actions = Node.FLAG_SCROLL_DOWN).className)
        assertEquals("android.widget.HorizontalScrollView", node(id = 13, role = 12, actions = Node.FLAG_SCROLL_RIGHT).className)
        assertEquals("android.widget.GridView", node(id = 14, role = 21).className)
    }

    @Test fun decodeReadsNodesAndSkipsUnnamedGroups() {
        val w = WireWriter()
        // Unnamed group: skipped
        w.int(1); w.int(0); w.int(0); w.string(""); w.string(""); w.string("")
        w.float(0.0); w.float(0.0); w.float(300.0); w.float(200.0)
        w.float(0.0); w.float(0.0); w.float(300.0); w.float(200.0)
        w.int(0); w.int(0); w.int(0); w.int(0); w.int(0); w.int(0)
        // Button: kept
        w.int(4); w.int(1); w.int(2); w.string("Play"); w.string(""); w.string("Starts song")
        w.float(10.0); w.float(20.0); w.float(80.0); w.float(40.0)
        w.float(10.0); w.float(30.0); w.float(80.0); w.float(30.0)
        w.int(1); w.int(3L or Node.FLAG_LONG_PRESS); w.int(0); w.int(5); w.int(3); w.int(40)

        val decoded = Node.decode(w.toByteArray())
        assertEquals(1, decoded.size)
        assertEquals(4L, decoded[0].id)
        assertEquals("Play", decoded[0].label)
        assertEquals("Starts song", decoded[0].hint)
        assertEquals(3L or Node.FLAG_LONG_PRESS, decoded[0].actions)
        assertEquals(30.0, decoded[0].vy, 0.0)
        assertEquals(30.0, decoded[0].vh, 0.0)
        assertEquals(5L, decoded[0].order)
        assertEquals(3L, decoded[0].posInSet)
        assertEquals(40L, decoded[0].setSize)
    }

    @Test fun hitTestUsesVisibleRectAndPaintOrder() {
        val back = node(id = 1, role = 2, label = "Back", x = 12.0, y = 12.0, w = 80.0, h = 36.0, order = 0)
        val close = node(id = 2, role = 2, label = "Close", x = 320.0, y = 12.0, w = 56.0, h = 36.0, order = 5)
        // Row scrolled halfway above scroll container's top (y = 60): full box covers Back,
        // visible rect starts at y = 60.
        val scrolled = node(
            id = 3, role = 27, label = "Row 1",
            x = 0.0, y = 20.0, w = 390.0, h = 90.0,
            vx = 0.0, vy = 60.0, vw = 390.0, vh = 50.0,
            order = 2,
        )
        // Row visible behind floating Close button, later in tree order but lower paint order.
        val behindClose = node(id = 4, role = 27, label = "Row 0", x = 0.0, y = 0.0, w = 390.0, h = 60.0, order = 3)

        val nodes = listOf(back, close, scrolled, behindClose)
        // Back is outside scrolled's visible rect; behindClose has higher order than back,
        // so test scrolled vs back separately and close vs behindClose together.
        assertEquals(1, Node.hitTest(listOf(back, scrolled), 52.0, 30.0))
        assertEquals(3, Node.hitTest(listOf(back, scrolled), 200.0, 80.0))
        assertEquals(View.NO_ID, Node.hitTest(listOf(back, scrolled), 200.0, 30.0))
        assertEquals(2, Node.hitTest(nodes, 348.0, 30.0))
        assertEquals(4, Node.hitTest(nodes, 200.0, 30.0))
    }

    @Test fun hitTestRowAndInnerButtonStops() {
        val row = node(id = 2, role = 27, label = "One 3:45 Like One", x = 0.0, y = 0.0, w = 360.0, h = 48.0, states = 0L, actions = 32L)
        val like = node(id = 6, role = 2, label = "Like One", x = 280.0, y = 4.0, w = 72.0, h = 40.0)
        val nodes = listOf(row, like)

        assertEquals(2, Node.hitTest(nodes, 40.0, 24.0))
        assertEquals(6, Node.hitTest(nodes, 310.0, 24.0))
    }

    @Test fun checkedAndSelectedStates() {
        for (role in longArrayOf(4, 5, 6, 31, 41, 42)) {
            val off = node(id = 1, role = role, states = 1L)
            assertTrue("role $role should be checkable", off.isCheckable)
            assertFalse("role $role unchecked", off.isChecked)
            assertFalse("role $role unselected", off.isSelected)

            val on = node(id = 2, role = role, states = 1L or 4L)
            assertTrue("role $role should be checkable", on.isCheckable)
            assertTrue("role $role checked", on.isChecked)
            assertFalse("role $role checked is not selected", on.isSelected)

            val selected = node(id = 3, role = role, states = 16L)
            assertTrue("role $role should be checkable", selected.isCheckable)
            assertFalse("role $role selected is not checked", selected.isChecked)
            assertTrue("role $role explicitly selected", selected.isSelected)
        }

        // Tabs, rows, list items, tree items, cells and headers carry their
        // chosen state in AccessChecked (4) after ui.platformChoice or
        // mobile.BottomBar, and TalkBack announces them through isSelected.
        for (role in longArrayOf(18, 22, 23, 24, 26, 27, 49)) {
            val off = node(id = 1, role = role, states = 1L)
            assertFalse("role $role is not checkable", off.isCheckable)
            assertFalse("role $role unchosen is not checked", off.isChecked)
            assertFalse("role $role unchosen is not selected", off.isSelected)

            val chosen = node(id = 2, role = role, states = 1L or 4L)
            assertFalse("role $role is not checkable", chosen.isCheckable)
            assertFalse("role $role chosen is not checked", chosen.isChecked)
            assertTrue("role $role chosen via AccessChecked is selected", chosen.isSelected)

            val selected = node(id = 3, role = role, states = 16L)
            assertFalse("role $role is not checkable", selected.isCheckable)
            assertFalse("role $role selected is not checked", selected.isChecked)
            assertTrue("role $role chosen via AccessSelected is selected", selected.isSelected)
        }

        val buttonOff = node(id = 1, role = 2, states = 1L)
        assertFalse(buttonOff.isCheckable)
        assertFalse(buttonOff.isChecked)
        assertFalse(buttonOff.isSelected)

        val buttonSelected = node(id = 2, role = 2, states = 16L)
        assertFalse(buttonSelected.isCheckable)
        assertFalse(buttonSelected.isChecked)
        assertTrue(buttonSelected.isSelected)

        val buttonChecked = node(id = 3, role = 2, states = 4L)
        assertFalse(buttonChecked.isCheckable)
        assertFalse(buttonChecked.isChecked)
        assertTrue(buttonChecked.isSelected)
    }

    @Test fun contentChangedEventMarksSubtreeWhenEnabled() {
        val sent = mutableListOf<Pair<Int, Int>>()
        notifyAccessibilityContentChanged(enabled = true) { eventType, changeTypes ->
            sent.add(eventType to changeTypes)
        }
        assertEquals(
            listOf(AccessibilityEvent.TYPE_WINDOW_CONTENT_CHANGED to AccessibilityEvent.CONTENT_CHANGE_TYPE_SUBTREE),
            sent,
        )
    }

    @Test fun contentChangedEventSkippedWhenDisabled() {
        var called = false
        notifyAccessibilityContentChanged(enabled = false) { _, _ -> called = true }
        assertFalse(called)
    }
}
