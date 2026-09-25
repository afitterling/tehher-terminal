# termctl: this space is monitored. Shown on every login shell.
if [ -n "$PS1" ] && [ -z "$TERMCTL_NOTICE_SHOWN" ]; then
  export TERMCTL_NOTICE_SHOWN=1
  printf '\033[2m[termctl] This session is recorded and all activity is logged.\033[0m\n'
fi
export HISTTIMEFORMAT='%F %T '
shopt -s histappend 2>/dev/null
