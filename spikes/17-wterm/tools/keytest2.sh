#!/bin/sh
# keytest2.sh FLAGS: Mac-shaped synthetic keys (Option+a is "å") into a program reading in kitty mode FLAGS
P=${P17:-$HOME/.agentyard-spike/p17}; rm -f $P/out/keys-$1.txt
$P/ev2.sh "
p17.run('clear; kt.py keys $1 3'); await p17.sleep(700);
p17.key('å','KeyA',{altKey:true}); await p17.sleep(80);
p17.key('∫','KeyB',{altKey:true}); await p17.sleep(80);
p17.key('Enter','Enter',{shiftKey:true}); await p17.sleep(80);
p17.key('[','BracketLeft',{ctrlKey:true}); await p17.sleep(80);
p17.key('i','KeyI',{ctrlKey:true}); await p17.sleep(80);
p17.key('k','KeyK',{metaKey:true}); await p17.sleep(300);
const palette = !!document.querySelector('[cmdk-root]');
document.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',code:'Escape',bubbles:true})); await p17.sleep(200);
p17.pane().widget.focus(); await p17.sleep(100);
p17.key('h','KeyH'); await p17.sleep(80);
p17.key('c','KeyC',{ctrlKey:true});
await p17.waitText('KEYS-DONE', 6000); return {palette}" ; sed -n 2p $P/out/keys-$1.txt
