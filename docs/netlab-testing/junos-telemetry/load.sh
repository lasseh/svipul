#!/usr/bin/env bash
# Usage: load.sh NAME ADDRESS DEST SIZE COUNT
#
# Starts COUNT rapid pings of SIZE bytes from the node at ADDRESS to DEST,
# in tmux session NAME, output in results/jt/NAME.log. Run from ~/svipul
# on c-lab-srv-1 with SSHPASS set to the nodes' admin password.
#
# COUNT is what ends it. A ping on Junos outlives an ssh client that is
# killed without a terminal, so a timeout around this would leave it
# running. With -tt, `tmux send-keys -t NAME C-c` reaches the device and
# stops it early.
set -euo pipefail
[ $# -eq 5 ] || { echo "usage: $0 NAME ADDRESS DEST SIZE COUNT" >&2; exit 2; }
mkdir -p results/jt
tmux new-session -d -s "$1" -e "SSHPASS=$SSHPASS" \
	"sshpass -e ssh -tt -q -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null admin@$2 'ping $3 rapid size $4 count $5' >results/jt/$1.log 2>&1"
