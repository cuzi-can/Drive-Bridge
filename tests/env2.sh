S=/path/to/scratch; pkill -f 'bin/db -'; sleep .3; cd $S/t; [ "$1" = keep ] || rm -rf A B ad bd; mkdir -p A/src A/in B/dst; [ -f A/src/big.bin ] || ln big.bin A/src/big.bin; echo secret > ad-secret; ln -sfn / A/link
b(){ ip netns exec pc $S/bin/db -headless -name PC2 -data $S/t/bd -temp $S/t/bt -roots $S/t/B >pc.log 2>&1 & }
a(){ ip netns exec ph $S/bin/db -headless -name Phone2 -data $S/t/ad -temp $S/t/at -roots $S/t/A >ph.log 2>&1 & }
a; b; sleep .5
