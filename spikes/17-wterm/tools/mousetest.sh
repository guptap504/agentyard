#!/bin/sh
# mousetest.sh: three wheel notches down and a click with mouse tracking on; then three notches with it off on the alternate screen
P=${P17:-$HOME/.agentyard-spike/p17}; rm -f $P/out/mouse.txt $P/out/altnomouse.txt
$P/ev2.sh "
const wheel = async () => { const el = p17.pane().el; const r = el.getBoundingClientRect(); const tgt = document.elementFromPoint(r.left + 200, r.top + 100) ?? el;
  for (let i = 0; i < 3; i++) { tgt.dispatchEvent(new WheelEvent('wheel', { deltaY: 100, deltaMode: 0, clientX: r.left + 200, clientY: r.top + 100, bubbles: true, cancelable: true })); await p17.sleep(60); } return tgt.className; };
p17.run('clear; kt.py mouse'); await p17.sleep(800);
const t1 = await wheel();
const el = p17.pane().el; const r = el.getBoundingClientRect(); const tgt = document.elementFromPoint(r.left + 200, r.top + 100) ?? el;
for (const type of ['mousedown','mouseup']) tgt.dispatchEvent(new MouseEvent(type, { button: 0, buttons: type==='mousedown'?1:0, clientX: r.left + 200, clientY: r.top + 100, bubbles: true }));
await p17.waitText('MOUSE-DONE', 6000);
p17.run('clear; kt.py altnomouse'); await p17.sleep(800);
await wheel(); await p17.waitText('ALT-DONE', 6000); return t1"
echo "tracking: $(cat $P/out/mouse.txt)"; echo "alt screen, no tracking: $(cat $P/out/altnomouse.txt)"
