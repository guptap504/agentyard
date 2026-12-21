#!/bin/sh
# keytest2.sh FLAGS: Mac-shaped synthetic keys (Option+a is "å") into a program reading in kitty mode FLAGS
P=${P18:-$HOME/.agentyard-spike/p18}; rm -f $P/out/keys-$1.txt
$P/ev2.sh "
p18.run('clear; kt.py keys $1 3'); await p18.sleep(700);
p18.key('å','KeyA',{altKey:true}); await p18.sleep(80);
p18.key('∫','KeyB',{altKey:true}); await p18.sleep(80);
p18.key('Enter','Enter',{shiftKey:true}); await p18.sleep(80);
p18.key('[','BracketLeft',{ctrlKey:true}); await p18.sleep(80);
p18.key('i','KeyI',{ctrlKey:true}); await p18.sleep(80);
p18.key('k','KeyK',{metaKey:true}); await p18.sleep(300);
const palette = !!document.querySelector('[cmdk-root]');
__sm.set({palette:false}); await p18.sleep(300);
p18.pane().widget.focus(); await p18.sleep(100);
p18.key('h','KeyH'); await p18.sleep(80);
p18.key('c','KeyC',{ctrlKey:true});
await p18.waitText('KEYS-DONE', 6000); return {palette}" ; sed -n 2p $P/out/keys-$1.txt
