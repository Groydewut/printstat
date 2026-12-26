//go:build !bindings

package main

// bindingsMode в обычной сборке всегда false.
func bindingsMode() bool { return false }

// runBindingsGeneration не вызывается в обычной сборке; заглушка нужна,
// чтобы main.go компилировался независимо от тега bindings.
func runBindingsGeneration() int { return 1 }
