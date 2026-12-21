// The platform, on its own: the canvas's sandboxed frame (canvas/) uses
// it too, and must not load the Wails runtime that lib/api.ts brings.
export const isMac = navigator.userAgent.includes("Mac");
