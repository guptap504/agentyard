#!/bin/sh
# keytest.sh FLAGS: the kitty keys test in the shown terminal
P=${P18:-$HOME/.agentyard-spike/p18}; rm -f $P/out/keys-$1.txt
$P/ev2.sh "
p18.run('clear; kt.py keys $1 3'); await p18.sleep(700);
p18.key('Enter','Enter',{shiftKey:true}); await p18.sleep(80);
p18.key('Escape','Escape'); await p18.sleep(80);
p18.key('i','KeyI',{ctrlKey:true}); await p18.sleep(80);
p18.key('a','KeyA',{altKey:true}); await p18.sleep(80);
p18.key('a','KeyA'); await p18.sleep(80);
p18.key('c','KeyC',{ctrlKey:true});
return await p18.waitText('KEYS-DONE', 6000)" >/dev/null; sed -n 2p $P/out/keys-$1.txt
