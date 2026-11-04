// Package drom разбирает страницы auto.drom.ru: выдачу и карточку объявления.
// Данные берутся из JSON, встроенного в страницу, а не из вёрстки.
package drom

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"

	"golang.org/x/text/encoding/charmap"
)

var (
	// ErrNoData: на странице нет ожидаемого JSON. Сменилась вёрстка или пришла заглушка.
	ErrNoData = errors.New("drom: page has no listing data")
	// ErrNotFound: объявление удалено, Drom отдаёт страницу «не существует».
	ErrNotFound = errors.New("drom: listing not found")
)

var (
	scriptRe   = regexp.MustCompile(`(?s)<script([^>]*)>(.*?)</script>`)
	cp1251Meta = regexp.MustCompile(`(?i)charset=['"]?windows-1251`)
)

// toUTF8 перекодирует страницу: Drom отдаёт windows-1251.
func toUTF8(page []byte) ([]byte, error) {
	head := page[:min(len(page), 2048)]
	if !cp1251Meta.Match(head) {
		return page, nil
	}
	out, err := charmap.Windows1251.NewDecoder().Bytes(page)
	if err != nil {
		return nil, fmt.Errorf("decode windows-1251: %w", err)
	}
	return out, nil
}

// findScript ищет первый <script>, у которого в атрибутах есть attr, а в теле — marker.
// На странице несколько application/json, нужный отличается содержимым.
func findScript(page []byte, attr, marker string) ([]byte, bool) {
	for _, m := range scriptRe.FindAllSubmatch(page, -1) {
		if bytes.Contains(m[1], []byte(attr)) && bytes.Contains(m[2], []byte(marker)) {
			return bytes.TrimSpace(m[2]), true
		}
	}
	return nil, false
}
