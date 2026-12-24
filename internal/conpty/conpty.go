// Package conpty runs a program in a Windows pseudo-console of its own
// (nothing here on other systems, which have pseudo-terminals).
//
// A pseudo-console isn't a pipe: a conhost process reads what the program
// writes, and writes what a terminal should read. Which conhost matters.
// The one in Windows (up to 11 24H2 at least) keeps a screen of its own and
// draws that for the terminal: images, which it doesn't know, are lost.
// OpenConsole, Microsoft's newer build of it, which Rex ships beside
// rex.exe and runs its own windows in, passes on what the program wrote.
// Start takes either.
package conpty
