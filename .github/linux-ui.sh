#!/bin/bash
# Run by the Linux UI smoke test (workflows/linux-ui.yml) on a virtual screen: starts ./k8s-buddy,
# clicks its buddy and saves screenshots to out/.
set -uo pipefail
mkdir -p out; data="$(mktemp -d)"
printf 'apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n' > "$data/kubeconfig"
xsetroot -solid '#2e5f4f' 2>/dev/null
xfwm4 --compositor=on >/dev/null 2>&1 &
xfce4-panel --disable-wm-check >/dev/null 2>&1 &
sleep 4
./k8s-buddy --data-dir "$data" --kubeconfig "$data/kubeconfig" -v > "$data/log" 2>&1 &
pid=$!
failed=0
fail() { echo "::error::$1"; failed=1; }
shot() { import -window root "out/$1.png"; }
# wait_for WIDTH: waits for a window of that width and prints where it is.
wait_for() {
  for _ in $(seq 40); do
    at="$(wmctrl -lG | awk -v w="$1" '$5 == w {print $3, $4; exit}')"
    [ -n "$at" ] && { echo "$at"; return 0; }
    sleep 0.5
  done
  return 1
}
click() { xdotool mousemove "$1" "$2" sleep 0.2 click 1; }

if at="$(wait_for 280)"; then
  sleep 4; shot buddy
  read -r x y <<< "$at"; x=$((x + 214)); y=$((y + 130)) # the middle of the buddy
  # Its window is transparent: the desktop shows beside it.
  corner="$(import -window root -crop "1x1+$((x - 200))+$y" -depth 8 txt:- | grep -o '#[0-9A-F]\{6\}' | head -1)"
  desktop="$(import -window root -crop 1x1+800+500 -depth 8 txt:- | grep -o '#[0-9A-F]\{6\}' | head -1)"
  [ "$corner" = "$desktop" ] || fail "the buddy's window isn't transparent: $corner beside it, the desktop is $desktop"
  click "$x" "$y"
  wait_for 400 > /dev/null || fail 'a click on the buddy did not open the panel'
  sleep 2; shot panel
  click "$x" "$y"
  wait_for 1280 > /dev/null || fail 'a second click on the buddy did not open the overview'
  sleep 4; shot overview
else
  fail 'the buddy is not on screen'; shot none
fi
wmctrl -lG
if kill -0 "$pid" 2>/dev/null; then
  kill "$pid"
  for _ in $(seq 20); do kill -0 "$pid" 2>/dev/null || break; sleep 0.5; done
  kill -0 "$pid" 2>/dev/null && { fail 'k8s-buddy was asked to quit and kept running'; kill -9 "$pid"; }
else
  fail 'k8s-buddy ended by itself'
fi
sed -E 's/([?&]t(oken)?=)[^"& ]+/\1hidden/g' "$data/log" | tee out/k8s-buddy.log | tail -40
exit "$failed"
