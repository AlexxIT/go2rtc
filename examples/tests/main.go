package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"time"
)

func main() {
	if len(os.Args) >= 4 && os.Args[1] == "-helper" {
		if err := runFixture(os.Args[2], os.Args[3], os.Args[4:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(mainCode())
}

func helperArgs(mode, dir string, args ...string) []string {
	return append([]string{os.Args[0], "-helper", mode, dir}, args...)
}

func envDefault(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func mainCode() int {
	binary := flag.String("bin", envDefault("GO2RTC_BIN", "./go2rtc"), "path to the compiled go2rtc executable")
	artifacts := flag.String("artifacts", envDefault("GO2RTC_ARTIFACTS", os.TempDir()), "directory for logs and media samples")
	filter := flag.String("run", ".", "regular expression selecting scenario names")
	list := flag.Bool("list", false, "list matching scenarios without running them")
	failfast := flag.Bool("failfast", false, "stop after the first failed scenario")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		return 2
	}
	pattern, err := regexp.Compile(*filter)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	selected := 0
	needBinary := false
	for _, tc := range scenarios("", "") {
		if !pattern.MatchString(tc.name) {
			continue
		}
		selected++
		needBinary = needBinary || tc.name != "MediaValidators"
		if *list {
			fmt.Println(tc.name)
		}
	}
	if selected == 0 {
		fmt.Fprintln(os.Stderr, "no matching scenarios")
		return 2
	}
	if *list {
		return 0
	}
	if runtime.GOOS != "linux" {
		fmt.Fprintln(os.Stderr, "integration scenarios currently require Linux")
		return 2
	}
	if needBinary {
		*binary, err = filepath.Abs(*binary)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if _, err = exec.LookPath(*binary); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	bins := []string{"ffmpeg", "ffprobe"}
	if needBinary {
		bins = append(bins, "ps")
	}
	for _, bin := range bins {
		if _, err = exec.LookPath(bin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
	}
	if err = os.MkdirAll(*artifacts, 0755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	root, err := os.MkdirTemp(*artifacts, "go2rtc-integration-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	root, err = filepath.Abs(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Println("Artifacts:", root)
	if errs := runCase(testCase{name: "Fixture", run: func(s *scenario) { makeFixture(s, root) }}); len(errs) != 0 {
		for _, err := range errs {
			fmt.Fprintln(os.Stderr, err)
		}
		return 1
	}
	start := time.Now()
	passed, failed := 0, 0
	for _, tc := range scenarios(root, *binary) {
		if !pattern.MatchString(tc.name) {
			continue
		}
		fmt.Println("RUN ", tc.name)
		ts := time.Now()
		errs := runCase(tc)
		if len(errs) == 0 {
			passed++
			fmt.Printf("PASS %s (%s)\n", tc.name, time.Since(ts).Round(time.Millisecond))
		} else {
			failed++
			fmt.Printf("FAIL %s (%s)\n", tc.name, time.Since(ts).Round(time.Millisecond))
			for _, err := range errs {
				fmt.Println(err)
			}
			if *failfast {
				break
			}
		}
	}
	fmt.Printf("%d passed, %d failed, %d not run (%s)\n", passed, failed, selected-passed-failed, time.Since(start).Round(time.Millisecond))
	if failed != 0 {
		return 1
	}
	return 0
}
