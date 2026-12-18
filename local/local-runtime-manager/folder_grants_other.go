//go:build !darwin || !lazymind_unsigned_test

package main

func unsignedDesktopFolderGrants(string) map[string]bool { return nil }
