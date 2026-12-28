package main

import (
	"strconv"
	"strings"
)

func first(list ...string) string {
	for _, s := range list {
		if s != "" {
			return s
		}
	}
	return ""
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func same(a, b string) bool { return strings.EqualFold(a, b) }

func itoa(n int) string { return strconv.Itoa(n) }
