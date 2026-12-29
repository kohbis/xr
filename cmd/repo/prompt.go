package repo

import (
	"bufio"
	"fmt"
	"strings"
)

func promptOptional(reader *bufio.Reader, label, defaultValue string) string {
	if defaultValue != "" {
		fmt.Printf("%s [%s]: ", label, defaultValue)
	} else {
		fmt.Printf("%s: ", label)
	}
	text, _ := reader.ReadString('\n')
	text = strings.TrimSpace(text)
	if text == "" {
		return defaultValue
	}
	return text
}

func promptRequired(reader *bufio.Reader, label string) string {
	for {
		v := promptOptional(reader, label, "")
		if strings.TrimSpace(v) != "" {
			return v
		}
		fmt.Println("Value is required.")
	}
}
