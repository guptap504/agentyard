package app

// Schedule asks for the sheet of a scheduled task: one that exists by its ID,
// or a new one, with what's known of it.
type Schedule struct {
	ID, Agent, Message string
}
