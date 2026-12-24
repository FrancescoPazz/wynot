# wynot: remembers when commands work, so it can tell what broke them.
__wynot_first=
__wynot_debug() {
  # The first command after the prompt. Used to recognise the history entry.
  [[ -n $__wynot_ready && -z $COMP_LINE ]] || return 0
  __wynot_ready=
  __wynot_first=$BASH_COMMAND
}
__wynot_precmd() {
  local code=$? line
  if [[ -n $__wynot_first ]]; then
    line=$(HISTTIMEFORMAT= builtin history 1)
    [[ $line =~ ^[[:space:]]*[0-9]+\*?[[:space:]]{1,2}(.*)$ ]] && line=${BASH_REMATCH[1]}
    # Commands typed with a leading space are not in the history. In that case
    # the last entry is an older command and must not get the blame.
    [[ $line == *"${__wynot_first%%[[:space:]]*}"* && $line != ' '* ]] && @WYNOT@ hook $code bash "$line"
    __wynot_first=
  fi
  return $code
}
__wynot_arm() { __wynot_ready=1; }
if [[ -n ${bash_preexec_imported:-}${__bp_imported:-} ]]; then
  __wynot_preexec() { [[ $1 == ' '* ]] || __wynot_line=$1; }
  __wynot_bp_precmd() {
    local code=$?
    [[ -n $__wynot_line ]] && @WYNOT@ hook $code bash "$__wynot_line"
    __wynot_line=
    return $code
  }
  preexec_functions+=(__wynot_preexec)
  precmd_functions=(__wynot_bp_precmd "${precmd_functions[@]}")
elif [[ -z $(trap -p DEBUG) ]]; then
  trap '__wynot_debug' DEBUG
  if [[ $(declare -p PROMPT_COMMAND 2>/dev/null) == 'declare -a'* ]]; then
    PROMPT_COMMAND=(__wynot_precmd "${PROMPT_COMMAND[@]}" __wynot_arm)
  else
    PROMPT_COMMAND="__wynot_precmd${PROMPT_COMMAND:+; $PROMPT_COMMAND}; __wynot_arm"
  fi
else
  echo 'wynot: another tool already uses the DEBUG trap; load bash-preexec before wynot.' >&2
fi
