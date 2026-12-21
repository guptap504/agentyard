#!/bin/sh
# keytest.sh FLAGS: the kitty keys test in the shown terminal
P=${P17:-$HOME/.agentyard-spike/p17}; rm -f $P/out/keys-$1.txt
$P/ev2.sh "
p17.run('clear; kt.py keys $1 3'); await p17.sleep(700);
p17.key('Enter','Enter',{shiftKey:true}); await p17.sleep(80);
p17.key('Escape','Escape'); await p17.sleep(80);
p17.key('i','KeyI',{ctrlKey:true}); await p17.sleep(80);
p17.key('a','KeyA',{altKey:true}); await p17.sleep(80);
p17.key('a','KeyA'); await p17.sleep(80);
p17.key('c','KeyC',{ctrlKey:true});
return await p17.waitText('KEYS-DONE', 6000)" >/dev/null; sed -n 2p $P/out/keys-$1.txt
