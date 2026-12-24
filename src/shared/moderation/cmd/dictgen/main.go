// Command dictgen packs locally reviewed UTF-8 lists. It never downloads data.
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	swd "github.com/kirklin/go-swd"

	"vrmlanserver/src/shared/moderation/internal/wordpack"
)

func read(path string) []byte {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatal(err)
	}
	return data
}

func lines(data []byte) []string {
	if !utf8.Valid(data) {
		log.Fatal("invalid UTF-8")
	}
	return strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n")
}

// Regenerate aliases from source entries on every merge, including deletions.
func addSpellings(words map[string]bool) {
	aliases := make(map[string]bool)
	add := func(word string) {
		full, initials := wordpack.Spellings(word)
		if full == "" {
			return
		}
		aliases["@"+full] = true
		aliases["@"+initials] = true
	}
	for word := range words {
		add(strings.TrimPrefix(word, "*"))
	}
	engine, err := swd.New(swd.WithMaxGap(1))
	if err != nil {
		log.Fatal(err)
	}
	for word := range engine.Words() {
		for match := range engine.Matches(word) {
			if match.Word == word && wordpack.BlockedMatch(match) {
				add(wordpack.Compact(wordpack.Normalized(word)))
				break
			}
		}
	}
	// Omit ambiguous generated abbreviations only. Literal dictionary rules and
	// operator overrides remain authoritative.
	for entry := range words {
		if alias, ok := strings.CutPrefix(entry, "!@"); ok {
			delete(aliases, "@"+alias)
		}
	}
	fmt.Printf("%d phonetic aliases\n", len(aliases))
	maps.Copy(words, aliases)
}

func main() {
	out := flag.String("out", "src/shared/moderation/dictionary.bin", "destination")
	merge := flag.Bool("merge", false, "retain current entries")
	exclude := flag.String("exclude", "", "remove entries listed in file")
	numbers := flag.Bool("numbers", false, "include numeric entries, honoring the substring prefix")
	fixtures := flag.Bool("fixtures", false, "pack test samples without normalization")
	flag.Parse()
	if flag.NArg() == 0 && !*merge {
		log.Fatal("provide at least one input")
	}
	purpose := "names-v1"
	if *fixtures && (*out == "src/shared/moderation/dictionary.bin" || *exclude != "") {
		log.Fatal("fixtures require a separate -out and do not support -exclude")
	}
	if *fixtures {
		purpose = "tests-v1"
	}
	words := map[string]bool{}
	if *merge {
		data, err := wordpack.Decode(read(*out), purpose)
		if err != nil {
			log.Fatal(err)
		}
		for _, s := range lines(data) {
			if *fixtures || !strings.HasPrefix(s, "@") {
				words[s] = true
			}
		}
	}
	for _, path := range flag.Args() {
		var input []byte
		if path == "-" {
			// Allow an in-memory source without leaving a plaintext input file.
			var err error
			input, err = io.ReadAll(os.Stdin)
			if err != nil {
				log.Fatal(err)
			}
		} else {
			input = read(path)
		}
		for _, raw := range lines(input) {
			line := strings.TrimSpace(raw)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if *fixtures {
				words[line] = true
				continue
			}
			key := wordpack.Compact(wordpack.Normalized(line))
			if len(key) > 512 || utf8.RuneCountInString(key) < 2 {
				continue
			}
			if !*numbers && strings.TrimFunc(key, unicode.IsDigit) == "" {
				continue
			}
			switch {
			case strings.HasPrefix(line, "!@"):
				key = "!@" + key
			case strings.HasPrefix(line, "*"):
				key = "*" + key
			}
			words[key] = true
		}
	}
	if *exclude != "" {
		for _, line := range lines(read(*exclude)) {
			key := wordpack.Compact(wordpack.Normalized(line))
			if strings.HasPrefix(strings.TrimSpace(line), "!@") {
				delete(words, "!@"+key)
			} else {
				delete(words, key)
				delete(words, "*"+key)
			}
		}
	}
	for word := range words {
		if !*fixtures && strings.HasPrefix(word, "*") {
			delete(words, word[1:])
		}
	}
	if !*fixtures && len(words) > 0 {
		addSpellings(words)
	}
	data := []byte(strings.Join(slices.Sorted(maps.Keys(words)), "\n"))
	packed, err := wordpack.Encode(data, purpose)
	if err != nil {
		log.Fatal(err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(*out), ".dictionary-*")
	if err != nil {
		log.Fatal(err)
	}
	_, err = tmp.Write(packed)
	closeErr := tmp.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), *out)
	}
	if err != nil {
		os.Remove(tmp.Name())
		log.Fatal(err)
	}
	fmt.Printf("%d entries, %d bytes\n", len(words), len(packed))
}
