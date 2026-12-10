package adaptor

import (
	"bufio"
	"bytes"
	"io"
	"strings"

	"github.com/gin-gonic/gin"
	"jiewai-api/common"
)

func NewStreamScanner(body io.Reader) *bufio.Scanner {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(nil, 8<<20)
	return scanner
}

func StreamData(line string) (string, bool) {
	data, ok := strings.CutPrefix(line, "data:")
	return strings.TrimPrefix(data, " "), ok
}

// Native streams relay complete SSE frames so their event names and data survive.
func NewStreamFrameScanner(body io.Reader) *bufio.Scanner {
	scanner := NewStreamScanner(body)
	scanner.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		for start := 0; start < len(data); {
			next := bytes.IndexByte(data[start:], '\n')
			if next < 0 {
				break
			}
			end := start + next + 1
			if next == 0 || (next == 1 && data[start] == '\r') {
				return end, data[:end], nil
			}
			start = end
		}
		if atEOF && len(data) > 0 {
			return 0, nil, io.ErrUnexpectedEOF
		}
		return 0, nil, nil
	})
	return scanner
}

func StreamFrameData(frame string) string {
	var data []string
	for _, line := range strings.Split(frame, "\n") {
		if value, ok := StreamData(strings.TrimSuffix(line, "\r")); ok {
			data = append(data, value)
		}
	}
	return strings.Join(data, "\n")
}

func WriteStreamFrame(c *gin.Context, frame string) error {
	if !c.Writer.Written() {
		common.SetEventStreamHeaders(c)
	}
	if _, err := io.WriteString(c.Writer, frame); err != nil {
		return err
	}
	c.Writer.Flush()
	return nil
}
