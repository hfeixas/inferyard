#!/bin/bash
# Measures what a running agent costs while it only looks: idle-test.sh PID [seconds]
# Fails above half a percent of one core, or 40 MB. Give a new agent a few minutes to get to know the machine first.
P=$1; S=${2:-40}
used() { # hundredths of a second of processor time
  if [ -r /proc/$P/stat ]; then sed 's/.*) //' /proc/$P/stat | awk '{print $12 + $13 + $14 + $15}'
  else ps -o time= -p $P | awk -F'[:.]' '{t = 0; for (i = 1; i < NF; i++) t = t * 60 + $i; print t * 100 + $NF}'; fi
}
A=$(used); [ -n "$A" ] || { echo "no process $P"; exit 1; }
sleep "$S"
B=$(used); M=$(ps -o rss= -p $P)
awk -v a="$A" -v b="$B" -v s="$S" -v m="$M" 'BEGIN { p = (b - a) / s; m /= 1024; printf "%.2f%% of one core over %d s, %.0f MB\n", p, s, m; exit !(p < 0.5 && m < 40) }'
