#!/bin/sh
# cave-tools: stands in for the `rtk hook claude` PreToolUse handler.
#
# Calls made from inside a code-mode script run the command as typed: the script
# parses the output, so an RTK rewrite would hand it condensed text. Claude Code
# marks those calls by tool_use_id prefix (see isScriptToolUseId in
# cave-tools-config.js). A quote inside the command is escaped in the JSON, so
# command text cannot match the pattern. Everything else goes to RTK unchanged.
input=$(cat)
case "$input" in
  *'"tool_use_id":"toolu_cc_'* | *'"tool_use_id":"repl_'*) exit 0 ;;
esac
command -v rtk >/dev/null 2>&1 || exit 0
printf '%s' "$input" | rtk hook claude
