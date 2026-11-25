# Renders docs/demo/lemano.gif with VHS (https://github.com/charmbracelet/vhs).
#
# No server is involved: `lemano` is a shell function (demo.sh) that prints
# prepared output kept in web-01/, with the colour codes the real command
# writes on a terminal. The texts are written in the formats Lemano prints,
# for one server whose state changed between generations 4 and 5.
#
# From the repository root: vhs docs/demo/lemano.tape

Output docs/demo/lemano.gif

Set Shell bash
Set Width 1100
Set Height 820
Set FontSize 13
Set WindowBar Colorful
Set WindowBarSize 36
Set BorderRadius 10
Set Padding 28
Set Margin 36
Set MarginFill "docs/demo/margin.png"
Set Framerate 12
Set TypingSpeed 50ms
Set CursorBlink false
# The GIF starts at the diff: its first frame is what a reader sees before it plays.
Set LoopOffset 40%
Set Theme { "name": "lemano", "black": "#161614", "red": "#ff9585", "green": "#9fd49a", "yellow": "#e9c84a", "blue": "#8fb4e8", "magenta": "#c9a6e4", "cyan": "#86cdd1", "white": "#ecebe4", "brightBlack": "#8f8d84", "brightRed": "#ff9585", "brightGreen": "#9fd49a", "brightYellow": "#e9c84a", "brightBlue": "#8fb4e8", "brightMagenta": "#c9a6e4", "brightCyan": "#86cdd1", "brightWhite": "#ffffff", "background": "#161614", "foreground": "#ecebe4", "selection": "#3a3a35", "cursor": "#ffd915" }

Hide
Type "source docs/demo/demo.sh" Enter
Ctrl+L
Show

Type "lemano discover -f targets" Enter
Sleep 2500ms

Type "lemano state list web-01" Enter
Sleep 3500ms

Type "lemano diff web-01 4 5" Enter
Sleep 4500ms

# The revert's plan needs a whole screen: clear once, before it.
Ctrl+L
Type@30ms `lemano revert web-01 --to 4 --reload nginx \`
Enter
Type@30ms "  /etc/nginx/nginx.conf /root/.ssh/authorized_keys /etc/ufw/user.rules /etc/ufw/user6.rules"
Enter
Sleep 4s
Type "yes" Sleep 600ms Enter
Sleep 3s
Type "yes" Sleep 600ms Enter
Sleep 4s
