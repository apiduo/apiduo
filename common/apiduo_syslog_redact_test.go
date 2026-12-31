package common

import (
	"bytes"
	"github.com/gin-gonic/gin"
	"strings"
	"testing"
)

func TestSysLogAndSysErrorRedactCredentials(t *testing.T) {
	var buf bytes.Buffer
	prevW, prevEW := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = &buf, &buf
	defer func() { gin.DefaultWriter, gin.DefaultErrorWriter = prevW, prevEW }()

	SysError(LogText("channel test bad response: status=%d err=%v", 401, "Incorrect API key provided: sk-liveupstreamkey1234567890abcdef"))
	SysLog(LogText("upstream echoed %s", "sk-liveupstreamkey1234567890abcdef"))
	if strings.Contains(buf.String(), "sk-liveupstreamkey1234567890abcdef") {
		t.Fatalf("SysLog/SysError leaked upstream key to stdout/stderr: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "sk-***") {
		t.Fatalf("expected masked marker in log output, got: %s", buf.String())
	}
}
