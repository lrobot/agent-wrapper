package picker

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/lrobot/cld/internal/paths"
)

// PickMany selects a replacement set, in order. Cancel never means select all.
func PickMany(models []Model, current []string) ([]string, error) {
	fmt.Printf("Current catalog: %s\n", orNone(strings.Join(current, ", ")))
	if paths.FindInPath("fzf") != "" && IsTerminal(os.Stdin) {
		ids := make([]string, 0, len(models))
		for _, m := range models {
			ids = append(ids, m.ID)
		}
		cmd := exec.Command("fzf", "--multi", "--layout=reverse", "--height=60%", "--header=Tab: mark models; Enter: replace catalog; Esc: keep current")
		cmd.Stdin = strings.NewReader(strings.Join(ids, "\n") + "\n")
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && (exit.ExitCode() == 130 || exit.ExitCode() == 1) {
				return nil, nil
			}
			return nil, err
		}
		if line := strings.TrimSuffix(string(out), "\n"); line != "" {
			return strings.Split(line, "\n"), nil
		}
		return nil, nil
	}
	for i, m := range models {
		fmt.Printf("%3d) %s\n", i+1, m.ID)
	}
	answer, err := promptLine("Select models (e.g. 3,1 or all; blank keeps current): ")
	if err != nil {
		return nil, err
	}
	return parseSelection(answer, models)
}

func parseSelection(answer string, models []Model) ([]string, error) {
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return nil, nil
	}
	var ids []string
	if strings.EqualFold(answer, "all") {
		for _, m := range models {
			ids = append(ids, m.ID)
		}
		return ids, nil
	}
	seen := map[int]bool{}
	for _, token := range strings.Split(answer, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(token))
		if err != nil || n < 1 || n > len(models) {
			return nil, fmt.Errorf("invalid selection %q: enter numbers from 1 to %d", token, len(models))
		}
		if !seen[n] {
			ids = append(ids, models[n-1].ID)
			seen[n] = true
		}
	}
	return ids, nil
}
