package sys

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var charge = regexp.MustCompile(`(\d+)%`)

func battery() (percent int, onBattery bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := CommandContext(ctx, "/usr/bin/pmset", "-g", "batt").Output()
	m := charge.FindSubmatch(out)
	if err != nil || m == nil {
		return 0, false
	}
	percent, _ = strconv.Atoi(string(m[1]))
	return percent, strings.Contains(string(out), "'Battery Power'")
}
