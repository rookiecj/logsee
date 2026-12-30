//go:build !linux && !darwin

package main

import "io"

func interruptForegroundPipeline(io.Reader, io.Reader) {}
