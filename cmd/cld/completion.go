// completion.go: shell completion scripts.
package main

import (
	"fmt"
	"strings"
)

// The scripts call `cld --list`, which prints only instance names on stdout, so
// stderr diagnostics about disabled entries never leak into a completion list.

const bashCompletion = `_cld_completion() {
  if [[ $COMP_CWORD -eq 1 ]]; then
    COMPREPLY=( $(compgen -W "$(cld --list 2>/dev/null) completion --list --version" -- "${COMP_WORDS[1]}") )
  fi
}
complete -F _cld_completion cld
`

const zshCompletion = `#compdef cld
_cld() {
  local -a instances
  if (( CURRENT == 2 )); then
    instances=(${(f)"$(cld --list 2>/dev/null)"})
    _describe 'instance' instances
  fi
}
_cld
`

const pwshCompletion = `Register-ArgumentCompleter -Native -CommandName cld -ScriptBlock {
  param($wordToComplete, $commandAst, $cursorPosition)
  if ($commandAst.CommandElements.Count -le 2) {
    (& cld --list) -split "` + "`n" + `" | Where-Object { $_ -and $_ -like "$wordToComplete*" } | ForEach-Object {
      [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
    }
  }
}
`

// printCompletion emits the completion script for one shell.
func printCompletion(shell string) error {
	switch shell {
	case "bash":
		fmt.Print(bashCompletion)
		return nil
	case "zsh":
		fmt.Print(zshCompletion)
		return nil
	case "pwsh", "powershell":
		fmt.Print(pwshCompletion)
		return nil
	case "":
		return fmt.Errorf("completion requires a shell: %s", strings.Join([]string{"bash", "zsh", "pwsh"}, ", "))
	default:
		return fmt.Errorf("unknown shell %q (expected bash, zsh or pwsh)", shell)
	}
}
