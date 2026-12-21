// Command composegraph renders a docker-compose file's or a Kubernetes
// manifest's dependency graph to SVG (or Mermaid source, or PNG). The
// input format is detected automatically.
//
// Usage:
//
//	composegraph [flags] [input ...]
//
// With no input file (or "-"), source is read from stdin and output is
// written to stdout (or -o). With multiple compose input files, each
// FILE.yml is rendered to FILE.svg (or .mmd/.png) by default — pass
// -merge to instead merge them (docker-compose.yml +
// docker-compose.override.yml) into one graph.
//
//	composegraph docker-compose.yml > graph.svg
//	cat deployment.yaml service.yaml ingress.yaml | composegraph > graph.svg
//	composegraph -format mmd -o graph.mmd docker-compose.yml
//	composegraph a/docker-compose.yml b/docker-compose.yml         # writes a.svg, b.svg
//	composegraph -merge -o graph.svg docker-compose.yml docker-compose.override.yml
//	composegraph -format png -scale 2 -o graph.png docker-compose.yml
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	mermaid "github.com/zkrebbekx/go-mermaid"
	"github.com/zkrebbekx/go-mermaid/raster"

	"github.com/zkrebbekx/composegraph"
)

// version is set at build time via -ldflags "-X main.version=...".
var version = "dev"

// Output formats.
const (
	formatSVG = "svg"
	formatMMD = "mmd"
	formatPNG = "png"
)

var (
	errMergeNeedsTwo = errors.New("-merge requires at least 2 input files")
	errOutWithBatch  = errors.New("-o cannot be used with multiple input files")
	errBadFormat     = errors.New("unknown -format (want svg, mmd, or png)")
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "composegraph:", err)
		os.Exit(1)
	}
}

// options holds the parsed render flags.
type options struct {
	format string
	scale  float64
	opts   []mermaid.Option
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("composegraph", flag.ContinueOnError)
	fs.SetOutput(stderr)
	format := fs.String("format", formatSVG, "output format: svg, mmd, png")
	out := fs.String("o", "", "output file (single-input/-merge mode only; default stdout)")
	theme := fs.String("theme", "default", "color theme: default, dark, neutral, forest, base")
	scale := fs.Float64("scale", 1, "PNG scale factor")
	merge := fs.Bool("merge", false, "merge multiple compose files (docker-compose.yml + docker-compose.override.yml) into one graph, instead of batch mode")
	showVersion := fs.Bool("version", false, "print version and exit")
	fs.Usage = func() { usage(fs) }
	if err := fs.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		_, err := fmt.Fprintln(stdout, "composegraph", version)
		return err
	}

	o := options{format: *format, scale: *scale, opts: []mermaid.Option{mermaid.WithTheme(mermaid.Theme(*theme))}}

	files := fs.Args()
	if *merge {
		if len(files) < 2 {
			return errMergeNeedsTwo
		}
		return renderMerged(files, o, *out, stdout)
	}
	if len(files) > 1 {
		if *out != "" {
			return errOutWithBatch
		}
		return renderBatch(files, o, stderr)
	}

	src, err := readInput(firstArg(files), stdin)
	if err != nil {
		return err
	}
	mmd, err := composegraph.ToMermaid(src)
	if err != nil {
		return err
	}
	data, err := o.output(mmd)
	if err != nil {
		return err
	}
	return writeOutput(*out, data, stdout)
}

// output turns Mermaid source into the requested format.
func (o options) output(mmd string) ([]byte, error) {
	switch o.format {
	case formatMMD:
		return []byte(mmd), nil
	case formatPNG:
		return raster.PNG(mmd, o.scale, o.opts...)
	case formatSVG:
		return mermaid.Render(mmd, o.opts...)
	default:
		return nil, fmt.Errorf("%w: %q", errBadFormat, o.format)
	}
}

func writeOutput(out string, data []byte, stdout io.Writer) error {
	if out == "" || out == "-" {
		_, err := stdout.Write(data)
		return err
	}
	return writeFile(out, data)
}

func renderMerged(files []string, o options, out string, stdout io.Writer) error {
	srcs := make([][]byte, len(files))
	for i, f := range files {
		src, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			return err
		}
		srcs[i] = src
	}
	mmd, err := composegraph.ToMermaidMerged(srcs)
	if err != nil {
		return err
	}
	data, err := o.output(mmd)
	if err != nil {
		return err
	}
	return writeOutput(out, data, stdout)
}

// renderBatch renders each input file to a sibling output file, with the
// extension matching the format.
func renderBatch(files []string, o options, stderr io.Writer) error {
	ext, err := extFor(o.format)
	if err != nil {
		return err
	}
	for _, f := range files {
		src, err := os.ReadFile(filepath.Clean(f))
		if err != nil {
			return err
		}
		mmd, err := composegraph.ToMermaid(src)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		data, err := o.output(mmd)
		if err != nil {
			return fmt.Errorf("%s: %w", f, err)
		}
		dst := strings.TrimSuffix(f, filepath.Ext(f)) + ext
		if err := writeFile(dst, data); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(stderr, "wrote", dst); err != nil {
			return err
		}
	}
	return nil
}

func extFor(format string) (string, error) {
	switch format {
	case formatSVG, formatMMD, formatPNG:
		return "." + format, nil
	default:
		return "", fmt.Errorf("%w: %q", errBadFormat, format)
	}
}

func readInput(path string, stdin io.Reader) ([]byte, error) {
	if path == "" || path == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(filepath.Clean(path))
}

// writeFile writes data to path with os.Create, so the file mode follows the
// umask like any other file the user creates.
func writeFile(path string, data []byte) error {
	f, err := os.Create(filepath.Clean(path))
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func firstArg(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

func usage(fs *flag.FlagSet) {
	_, _ = fmt.Fprintf(fs.Output(), `composegraph %s - render a docker-compose dependency graph (pure Go)

Usage:
  composegraph [flags] [input ...]

Flags:
`, version)
	fs.PrintDefaults()
}
