# wynot: remembers when commands work, so it can tell what broke them.
__wynot_preexec() { __wynot_cmd=$1 }
__wynot_precmd() {
  local code=$?
  [[ -n $__wynot_cmd ]] || return $code
  local cmd=$__wynot_cmd
  __wynot_cmd=
  # A leading space means "keep this out of my history". Respect it.
  [[ $cmd == ' '* ]] || @WYNOT@ hook $code zsh "$cmd"
  return $code
}
autoload -Uz add-zsh-hook
add-zsh-hook preexec __wynot_preexec
# First in line, or $? would belong to some other hook.
precmd_functions=(__wynot_precmd ${precmd_functions:#__wynot_precmd})
