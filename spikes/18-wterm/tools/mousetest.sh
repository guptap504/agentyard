#!/bin/sh
# mousetest.sh: three wheel notches down and a click with mouse tracking on; then three notches with it off on the alternate screen
P=${P18:-$HOME/.agentyard-spike/p18}; rm -f $P/out/mouse.txt $P/out/altnomouse.txt
$P/ev2.sh "
const wheel = async () => { const el = p18.pane().el; // the terminal's rows, under anything else on screen
  const r = el.getBoundingClientRect(); const tgt = [...el.querySelectorAll('.term-row')].at(-20) ?? el;
  for (let i = 0; i < 3; i++) { tgt.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, deltaMode: 0, clientX: r.left + 200, clientY: r.top + 100, bubbles: true, cancelable: true })); await p18.sleep(60); } return tgt.className; };
p18.run('clear; kt.py mouse'); await p18.sleep(800);
const t1 = await wheel();
const el = p18.pane().el; const r = el.getBoundingClientRect(); const tgt = [...el.querySelectorAll('.term-row')].at(-20) ?? el;
for (const type of ['mousedown','mouseup']) tgt.dispatchEvent(new MouseEvent(type, { button: 0, buttons: type==='mousedown'?1:0, clientX: r.left + 200, clientY: r.top + 100, bubbles: true }));
await p18.waitText('MOUSE-DONE', 6000);
p18.run('clear; kt.py altnomouse'); await p18.sleep(800);
await wheel(); await p18.waitText('ALT-DONE', 6000); return t1"
echo "tracking: $(cat $P/out/mouse.txt)"; echo "alt screen, no tracking: $(cat $P/out/altnomouse.txt)"
