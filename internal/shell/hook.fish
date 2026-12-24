# wynot: remembers when commands work, so it can tell what broke them.
function __wynot_postexec --on-event fish_postexec
    set -l code $status
    # A leading space means "keep this out of my history". Respect it.
    if test -n "$argv[1]"; and not string match -q ' *' -- "$argv[1]"
        @WYNOT@ hook $code fish "$argv[1]"
    end
end
