package main

import (
	"fmt"
	"os"

	"github.com/charmbracelet/lipgloss"
	"github.com/spf13/cobra"
)

func main() {
	title := lipgloss.NewStyle().Bold(true).Render("macdr (mdr)")
	root := &cobra.Command{
		Use:   "macdr",
		Short: title + " — Personal macOS workstation maintenance & baseline doctor",
	}
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
