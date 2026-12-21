#!/bin/sh
# use.sh KIND: switch the app's widget (xterm, wterm, wterm-webgl), reload, show the demo agent
P=${P18:-$HOME/.agentyard-spike/p18}
$P/ev.sh "(localStorage.setItem('ay.term','$1'), setTimeout(()=>location.reload(),50), 'ok')" >/dev/null; sleep 4
$P/ev.sh '(__sm.show({kind:"agent",agent:"demo"}), "ok")' >/dev/null; sleep 3
$P/ev2.sh 'return p18.kind()'
