S=/path/to/scratch
pkill -f 'bin/db -android' ; pkill -f DriveBridge.exe; sleep 0.5
rm -rf $S/t/phone $S/t/pd $S/t/ptmp $S/wh/.wine/drive_c/test $S/wh/.wine/drive_c/dbdata
P=$S/t/phone; W=$S/wh/.wine/drive_c/test
mkdir -p $P/DCIM/Camera $P/Download "$P/Trip 2026/day: one/deep" $W/Videos $W/Docs
[ -f $S/t/v.webm ] || ffmpeg -nostdin -y -loglevel error -f lavfi -i testsrc2=s=1280x720:d=40 -f lavfi -i sine=d=40 -c:v libvpx -b:v 12M -deadline realtime -cpu-used 8 -c:a libvorbis $S/t/v.webm
[ -f $S/t/a.jpg ] || ffmpeg -nostdin -y -loglevel error -f lavfi -i testsrc=s=1600x1200:d=1 -frames:v 1 $S/t/a.jpg
[ -f $S/t/big.bin ] || head -c 600000000 /dev/urandom > $S/t/big.bin
cp $S/t/v.webm "$P/DCIM/Camera/beach.webm"; cp $S/t/a.jpg $P/DCIM/Camera/IMG_1.jpg; cp $S/t/a.jpg $P/DCIM/Camera/IMG_2.jpg
cp $S/t/v.webm $W/Videos/party.webm; ln $S/t/big.bin $P/Download/big.bin
echo hello > "$P/Trip 2026/day: one/note?.txt"; : > "$P/Trip 2026/empty.txt"; echo x > "$P/Trip 2026/day: one/deep/ünï 日本.txt"
echo '<script>document.title="pwned"</script>' > "$P/Download/x.html"
echo doc > $W/Docs/report.txt; echo keep > $W/Docs/keep.txt; for i in $(seq 1 900); do echo $i > $W/Docs/f$i.txt; done
( ( echo '{"nets":["192.168.50.20/24"],"roots":[{"name":"Internal storage","path":"'$P'"}]}'; exec sleep 3000 ) | ip netns exec ph $S/bin/db -android -name "Pixel 9" -data $S/t/pd -temp $S/t/ptmp > $S/t/ph.log 2>&1 & )
( ip netns exec pc $S/w.sh /home/user/drivebridge/DriveBridge.exe -headless -name DESK-PC -data 'C:\dbdata' > $S/t/pc.log 2>&1 & )
for i in $(seq 40); do grep -q UI $S/t/ph.log && grep -q UI $S/t/pc.log && break; sleep 0.25; done; cat $S/t/ph.log $S/t/pc.log
