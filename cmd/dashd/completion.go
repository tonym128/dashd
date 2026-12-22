package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/tonym128/dashd/internal/line"
	"github.com/tonym128/dashd/internal/model"
	"github.com/tonym128/dashd/internal/scan"
	"github.com/tonym128/dashd/internal/store"
	"github.com/tonym128/dashd/internal/tui"
)

// Shell completion. The scripts are generated from the parser's own commands,
// subcommands and flag set, so a new command or flag completes without a
// change here. They hold no defaults, which name the home directory of whoever
// generated them: packages ship the output.

// valueKind is what a flag's value completes to.
type valueKind int

const (
	valueNone  valueKind = iota // a switch: -json
	valueText                   // free text, nothing to offer
	valueFile                   // a path
	valueDir                    // a directory
	valueOneOf                  // one of a fixed set
	valueList                   // a comma-separated list from a fixed set
)

type completionFlag struct {
	name   string
	desc   string
	kind   valueKind
	values []string
	// onByDefault marks a switch only worth typing as -name=false.
	onByDefault bool
}

type completionCommand struct {
	name string
	desc string
	subs []string
}

// flagChoices are the flags that take fixed values, which the flag package
// has no way to express. The values come from the code that accepts them
// where it keeps a list.
func flagChoices() map[string]completionFlag {
	oneOf := func(v ...string) completionFlag { return completionFlag{kind: valueOneOf, values: v} }
	list := func(v ...string) completionFlag { return completionFlag{kind: valueList, values: v} }

	var periods []string
	presets := []string{"json"} // not a template: line.Render handles it itself
	for _, p := range tui.Periods {
		periods = append(periods, p.Key)
	}
	for name := range line.Presets {
		presets = append(presets, name)
	}
	slices.Sort(presets)
	agents := agentNames()

	return map[string]completionFlag{
		"agent":        list(agents...),
		"config":       {kind: valueFile},
		"fields":       list(line.FieldNames()...),
		"format":       oneOf("csv", "json"),
		"install":      oneOf("claude-code"),
		"otel-signals": list("traces", "metrics"),
		"period":       oneOf(periods...),
		"probe":        oneOf(agents...),
		"redact-paths": oneOf("none", "home", "basename", "hash"),
		"role":         oneOf(store.TokenRoleIngest, store.TokenRoleRead, store.TokenRoleAdmin),
		"template":     oneOf(presets...),
	}
}

// agentNames lists every agent dashd reads, as -agent and -probe name them.
func agentNames() []string {
	names := []string{model.AgentOpencode, model.AgentKilo}
	sources, _ := scan.DefaultSources("")
	for _, s := range sources {
		names = append(names, s.Agent)
	}
	for _, s := range scan.DefaultDBSources("") {
		names = append(names, s.Agent)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

var pathUsage = regexp.MustCompile(`^path to |\b(output|certificate|key) file\b`)

// completionFlags describes every flag in fs.
func completionFlags(fs *flag.FlagSet) []completionFlag {
	choices := flagChoices()
	var out []completionFlag
	fs.VisitAll(func(f *flag.Flag) {
		c, ok := choices[f.Name]
		b, isBool := f.Value.(interface{ IsBoolFlag() bool })
		switch {
		case ok:
		case isBool && b.IsBoolFlag():
			c.onByDefault = f.DefValue == "true"
		case f.Name == "home" || strings.HasSuffix(f.Name, "-dir"):
			c.kind = valueDir
		case strings.HasSuffix(f.Name, "-file"), strings.HasSuffix(f.Name, "-db"), pathUsage.MatchString(f.Usage):
			c.kind = valueFile
		default:
			c.kind = valueText
		}
		c.name, c.desc = f.Name, shortDescription(f.Usage)
		out = append(out, c)
	})
	return out
}

// completionCommands describes every command, taking the descriptions from
// the usage text.
func completionCommands() []completionCommand {
	var usage bytes.Buffer
	printUsage(&usage)
	_, text, _ := strings.Cut(usage.String(), "\nCommands:\n")
	text, _, _ = strings.Cut(text, "\nFlags:\n")
	descs := map[string]string{}
	for _, l := range strings.Split(text, "\n") {
		// Two spaces of indent exactly: deeper is a continuation line.
		if l, ok := strings.CutPrefix(l, "  "); ok && !strings.HasPrefix(l, " ") {
			name, desc, _ := strings.Cut(l, " ")
			descs[name] = shortDescription(desc)
		}
	}
	var out []completionCommand
	for _, c := range commands {
		out = append(out, completionCommand{name: c, desc: descs[c], subs: subcommands[c]})
	}
	return out
}

// shortDescription fits usage text on one line of a completion menu.
func shortDescription(s string) string {
	const limit = 90
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= limit {
		return string(r)
	}
	cut := string(r[:limit])
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:(") + "..."
}

// writeCompletion prints the completion script for shell.
func writeCompletion(out io.Writer, shell string) error {
	cmds, flags := completionCommands(), completionFlags(newFlagSet(&options{}, io.Discard))
	var script string
	switch shell {
	case "bash":
		script = bashCompletion(cmds, flags)
	case "zsh":
		script = zshCompletion(cmds, flags)
	case "fish":
		script = fishCompletion(cmds, flags)
	default:
		return fmt.Errorf("completion: unknown shell %q (want one of: %s)", shell, strings.Join(subcommands["completion"], ", "))
	}
	_, err := io.WriteString(out, script)
	return err
}

func commandNames(cmds []completionCommand) []string {
	var out []string
	for _, c := range cmds {
		out = append(out, c.name)
	}
	return out
}

// valueFlagNames are the flags that consume the next word.
func valueFlagNames(flags []completionFlag) []string {
	var out []string
	for _, f := range flags {
		if f.kind != valueNone {
			out = append(out, f.name)
		}
	}
	return out
}

// quoteAll quotes every word with quote and joins them with sep.
func quoteAll(words []string, quote func(string) string, sep string) string {
	out := make([]string, len(words))
	for i, w := range words {
		out[i] = quote(w)
	}
	return strings.Join(out, sep)
}

// ---------------------------------------------------------------- bash

// bashCompletion needs neither the bash-completion package nor bash 4, whose
// compopt macOS's own bash lacks. Bash shows no descriptions.
func bashCompletion(cmds []completionCommand, flags []completionFlag) string {
	var b strings.Builder
	b.WriteString(`# bash completion for dashd, generated by: dashd completion bash

# _dashd_offer adds the words that start with $cur, each after $pre.
_dashd_offer() {
    local w
    for w in "$@"; do
        [[ $w == "$cur"* ]] && COMPREPLY+=("$pre$w")
    done
}

# _dashd_offer_list completes the last item of a comma-separated list.
_dashd_offer_list() {
    if [[ $cur == *,* ]]; then
        pre=$pre${cur%,*},
        cur=${cur##*,}
    fi
    _dashd_offer "$@"
    compopt -o nospace 2>/dev/null
}

# _dashd_paths leaves paths to readline, which quotes them and expands ~.
# Bash before 4 has no compopt and gets the bare names.
_dashd_paths() {
    if [[ -z $pre ]] && compopt -o "$1" 2>/dev/null; then
        return
    fi
    local p IFS=$'\n'
    for p in $(compgen "$2" -- "$cur"); do
        COMPREPLY+=("$pre$p")
    done
}

`)
	fmt.Fprintf(&b, `_dashd_takes_value() {
    case $1 in
        %s) return 0 ;;
    esac
    return 1
}

`, quoteAll(valueFlagNames(flags), shellQuote, "|"))

	b.WriteString(`_dashd_value() {
    case $1 in
`)
	for _, f := range flags {
		action := ""
		switch f.kind {
		case valueNone:
			action = "_dashd_offer true false"
		case valueFile:
			action = "_dashd_paths default -f"
		case valueDir:
			action = "_dashd_paths dirnames -d"
		case valueOneOf:
			action = "_dashd_offer " + quoteAll(f.values, shellQuote, " ")
		case valueList:
			action = "_dashd_offer_list " + quoteAll(f.values, shellQuote, " ")
		default:
			continue
		}
		fmt.Fprintf(&b, "        %s) %s ;;\n", shellQuote(f.name), action)
	}
	b.WriteString(`    esac
}

_dashd() {
    local cur=${COMP_WORDS[COMP_CWORD]} prev=${COMP_WORDS[COMP_CWORD-1]}
    local pre= flag= cmd= sub= w i dash=-
    COMPREPLY=()

    # Bash splits words at = and :, so -period=7d arrives as three words, and
    # what follows a colon is the rest of a URL or an address.
    [[ $cur == : || $prev == : ]] && return
    if [[ $cur == = ]]; then
        flag=$prev cur=
    elif [[ $prev == = ]]; then
        flag=${COMP_WORDS[COMP_CWORD-2]}
    elif [[ $cur == -*=* ]]; then
        flag=${cur%%=*} pre=${cur%%=*}= cur=${cur#*=}
    elif [[ $prev == -* && $prev != *=* ]]; then
        w=${prev#-}
        _dashd_takes_value "${w#-}" && flag=$prev
    fi
    if [[ $flag == -* ]]; then
        flag=${flag#-}
        _dashd_value "${flag#-}"
        return
    fi

    # The command may follow any number of flags.
    for ((i = 1; i < COMP_CWORD; i++)); do
        w=${COMP_WORDS[i]}
        if [[ $w == -* ]]; then
            w=${w#-}
            if [[ ${COMP_WORDS[i+1]} == = ]]; then
                ((i += 2))
            elif _dashd_takes_value "${w#-}"; then
                ((i++))
            fi
        elif [[ -z $cmd ]]; then
            case $w in
`)
	fmt.Fprintf(&b, "                %s) cmd=$w ;;\n", quoteAll(commandNames(cmds), shellQuote, "|"))
	b.WriteString(`            esac
        elif [[ -z $sub ]]; then
            sub=$w
        fi
    done

    if [[ $cur != -* ]]; then
        if [[ -z $cmd ]]; then
`)
	fmt.Fprintf(&b, "            _dashd_offer %s\n", quoteAll(commandNames(cmds), shellQuote, " "))
	b.WriteString(`            return
        elif [[ -z $sub ]]; then
            case $cmd in
`)
	for _, c := range cmds {
		if len(c.subs) > 0 {
			fmt.Fprintf(&b, "                %s) _dashd_offer %s; return ;;\n", shellQuote(c.name), quoteAll(c.subs, shellQuote, " "))
		}
	}
	b.WriteString(`            esac
        fi
        [[ -n $cur ]] && return
    fi
    if [[ $cur == --* ]]; then
        dash=--
    fi
    cur=${cur#-} pre=$dash
    cur=${cur#-}
    _dashd_offer \
`)
	for i, f := range flags {
		name := f.name
		if f.onByDefault {
			name += "=false"
		}
		end := " \\\n"
		if i == len(flags)-1 {
			end = "\n"
		}
		b.WriteString("        " + shellQuote(name) + end)
	}
	b.WriteString(`}

complete -F _dashd dashd
`)
	return b.String()
}

// ---------------------------------------------------------------- zsh

var (
	zshSpecEscaper  = strings.NewReplacer(`\`, `\\`, `[`, `\[`, `]`, `\]`, `:`, `\:`)
	zshWordsEscaper = strings.NewReplacer(`\`, `\\`, ` `, `\ `, `(`, `\(`, `)`, `\)`, `:`, `\:`)
)

func zshCompletion(cmds []completionCommand, flags []completionFlag) string {
	var b strings.Builder
	b.WriteString(`#compdef dashd
# zsh completion for dashd, generated by: dashd completion zsh

_dashd() {
    local curcontext="$curcontext" state state_descr line
    local -A opt_args
    local -a commands flags

    commands=(
`)
	for _, c := range cmds {
		fmt.Fprintf(&b, "        %s\n", shellQuote(strings.ReplaceAll(c.name, ":", `\:`)+":"+c.desc))
	}
	b.WriteString("    )\n    flags=(\n")
	for _, f := range flags {
		// "-name=" takes its value after = or as the next word, "-name=-"
		// only after =.
		eq, value := "=", ":"+f.name+":"
		words := quoteAll(f.values, zshWordsEscaper.Replace, " ")
		switch f.kind {
		case valueNone:
			eq, value = "", ""
			if f.onByDefault {
				eq, value = "=-", "::value:(false true)"
			}
		case valueText:
			value += " "
		case valueFile:
			value += "_files"
		case valueDir:
			value += "_files -/"
		case valueOneOf:
			value += "(" + words + ")"
		case valueList:
			value += "_sequence compadd - " + words
		}
		fmt.Fprintf(&b, "        %s\n", shellQuote("-"+f.name+eq+"["+zshSpecEscaper.Replace(f.desc)+"]"+value))
	}
	b.WriteString(`    )
    # Flags work with one dash or two; offer two once one is typed that way.
    (( ${words[(I)--*]} )) && flags+=("${(@)flags/#-/--}")

    _arguments -C "${flags[@]}" '1: :->command' '2: :->action' && return 0

    case $state in
        command)
            _describe -t commands 'dashd command' commands
            ;;
        action)
            case ${line[1]} in
`)
	for _, c := range cmds {
		if len(c.subs) > 0 {
			fmt.Fprintf(&b, "                %s) compadd - %s ;;\n", shellQuote(c.name), quoteAll(c.subs, shellQuote, " "))
		}
	}
	b.WriteString(`                *) _message 'no more arguments' ;;
            esac
            ;;
    esac
}

# Works both autoloaded from fpath and sourced.
if [[ ${funcstack[1]} == _dashd ]]; then
    _dashd "$@"
else
    compdef _dashd dashd
fi
`)
	return b.String()
}

// ---------------------------------------------------------------- fish

// fishQuote single-quotes for fish, where a backslash escapes only itself
// and the quote.
func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func fishCompletion(cmds []completionCommand, flags []completionFlag) string {
	var b strings.Builder
	fmt.Fprintf(&b, `# fish completion for dashd, generated by: dashd completion fish

# The words before the cursor that are neither flags nor their values.
function __dashd_words
    set -l tokens (commandline -opc)
    set -e tokens[1]
    set -l skip 0
    for t in $tokens
        if test $skip = 1
            set skip 0
        else if string match -q -- '-*' $t
            contains -- (string replace -r -- '^--?' '' $t) %s
            and set skip 1
        else
            echo -- $t
        end
    end
end

function __dashd_at
    set -l words (__dashd_words)
    test "$words" = "$argv"
end

# Flags work with one dash or two; two are offered once one is typed that way.
function __dashd_two_dashes
    string match -q -- '--*' (commandline -opc) (commandline -ct)
end

# Completes the last item of a comma-separated list.
function __dashd_list
    set -l typed (commandline -ct | string replace -r -- '^--?[^=]*=' '' | string match -r -- '.*,')
    printf '%%s\n' "$typed"$argv
end

complete -c dashd -f
`, quoteAll(valueFlagNames(flags), fishQuote, " "))
	for _, c := range cmds {
		fmt.Fprintf(&b, "complete -c dashd -n __dashd_at -a %s -d %s\n", fishQuote(c.name), fishQuote(c.desc))
	}
	for _, c := range cmds {
		if len(c.subs) > 0 {
			fmt.Fprintf(&b, "complete -c dashd -n %s -a %s\n", fishQuote("__dashd_at "+c.name), fishQuote(strings.Join(c.subs, " ")))
		}
	}
	for _, f := range flags {
		value := ""
		switch f.kind {
		case valueNone:
			if f.onByDefault {
				value = " -a 'false true'"
			}
		case valueText:
			value = " -x"
		case valueFile:
			value = " -r -F"
		case valueDir:
			value = " -x -a '(__fish_complete_directories)'"
		case valueOneOf:
			value = " -x -a " + fishQuote(quoteAll(f.values, fishQuote, " "))
		case valueList:
			value = " -x -a " + fishQuote("(__dashd_list "+quoteAll(f.values, fishQuote, " ")+")")
		}
		fmt.Fprintf(&b, "complete -c dashd -o %s%s -d %s\n", fishQuote(f.name), value, fishQuote(f.desc))
		fmt.Fprintf(&b, "complete -c dashd -n __dashd_two_dashes -l %s%s -d %s\n", fishQuote(f.name), value, fishQuote(f.desc))
	}
	return b.String()
}
