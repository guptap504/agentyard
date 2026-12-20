// useIsMobile is shadcn's switch to a phone layout (the sidebar as a sheet
// over the page, its open state apart from the one the app keeps). This
// is a desktop app: its window can be narrower than shadcn's 768px phone
// width (its minimum is 760, and zooming narrows it more), and there the
// sidebar vanished and ⌘B toggled an unseen sheet. So never.
export function useIsMobile() {
  return false
}
