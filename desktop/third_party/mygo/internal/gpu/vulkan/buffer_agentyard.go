//go:build linux && !android && (amd64 || arm64 || loong64)

package vulkan

import (
	"fmt"
	"os"
	"unsafe"
)

// (agentyard): pictures of another process's, in DMA-BUFs of blue, green, red
// and alpha (scene.SurfaceBGRA), which dmabufTexture imports as it does video.

// drmProperties is VkPhysicalDeviceDrmPropertiesEXT.
type drmProperties struct {
	sType                                                uint32
	next                                                 unsafe.Pointer
	hasPrimary, hasRender                                uint32
	primaryMajor, primaryMinor, renderMajor, renderMinor int64
}

const stPhysicalDeviceProperties2, stDrmProperties = 1000059001, 1000353000

// BufferLayouts returns the DRM format modifiers of such pictures that the
// device the windows draw with imports, and which GPU that is, as its render
// node: another GPU's pictures aren't tried, for which a driver may end the
// program. It's none where windows draw without the GPU.
func BufferLayouts() (node string, modifiers []uint64) {
	if os.Getenv("MYGO_GPU") == "0" {
		return "", nil
	}
	d, err := acquireDevice(false)
	if err != nil {
		return "", nil
	}
	defer d.keep()
	get := instanceProc(d.instance, "vkGetPhysicalDeviceProperties2")
	if get == 0 || !d.dmabuf || d.vk.getMemoryFdProperties == 0 || d.inst.getPhysicalDeviceFormatProperties2 == 0 || d.inst.getPhysicalDeviceImageFormatProperties2 == 0 {
		return "", nil
	}
	drm := drmProperties{sType: stDrmProperties}
	all := struct {
		sType uint32
		next  unsafe.Pointer
		props [128]uint64 // VkPhysicalDeviceProperties, which is smaller
	}{sType: stPhysicalDeviceProperties2, next: unsafe.Pointer(&drm)}
	call(get, d.phys, uintptr(unsafe.Pointer(&all)))
	if drm.hasRender == 0 {
		return "", nil
	}
	return fmt.Sprintf("/dev/dri/renderD%d", drm.renderMinor), d.importModifiers(formatB8G8R8A8Unorm)
}
