//go:build !linux

package main

func dataIsEphemeral(string) bool { return false }
