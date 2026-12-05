# Records demo/demo.gif. Inference runs on a remote ollama box reached through an ssh tunnel:
#   ssh -f -N -L 11435:localhost:11434 <gpu-host>
#   vhs demo/demo.tape
Output demo/demo.gif
Set Shell zsh
Set FontSize 15
Set Width 1200
Set Height 720
Set Theme "Catppuccin Mocha"
Set TypingSpeed 35ms

Hide
Type "export LOOM_HOME=$(mktemp -d) PATH=$PWD/bin:$PATH M='--model ollama/qwen3:14b-q4_K_M --api-base http://localhost:11435/v1' && cd $(mktemp -d) && clear"
Enter
Show

Type "# headless: activity on stderr, the answer on stdout"
Enter
Type `loom -p "What OS and CPU is this machine? Use bash, answer in one line." $=M`
Enter
Sleep 40s

Type "# interactive TUI"
Enter
Type "loom $=M"
Enter
Sleep 2s
Type "Write fib.py printing the first 10 Fibonacci numbers, run it, and show the output."
Enter
Sleep 60s
Type "/status"
Enter
Sleep 3s
Ctrl+D
Sleep 1s
