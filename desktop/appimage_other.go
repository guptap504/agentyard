//go:build !linux

package main

func runInstalled() (bool, error) { return false, nil }
