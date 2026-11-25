# Defines `lemano` for the README recording: it prints prepared output.
# Source it from the repository root.
lemano() {
	d=docs/demo/web-01
	case "$1 $2" in
	"discover -f") cat "$d/discover.txt" ;;
	"state list") cat "$d/state-list.txt" ;;
	"diff web-01") cat "$d/diff.txt" ;;
	"revert web-01")
		cat "$d/revert-plan.txt"
		printf '  Enter a value: '
		read -r answer
		[ "$answer" = yes ] || return 1
		echo
		sleep 1
		cat "$d/revert-keep.txt"
		printf '  Enter a value: '
		read -r answer
		echo
		sleep 1
		[ "$answer" = yes ] && cat "$d/revert-done.txt"
		;;
	esac
}

# A prompt that sets the commands apart from the output.
PS1='\[\e[2m\]web-01:~\[\e[0m\] \[\e[38;2;255;217;21m\]$\[\e[0m\] '
