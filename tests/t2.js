const {open,ok,bad,idle,S}=require('./lib');const fs=require('fs'),cp=require('child_process');const T=S+'/t/';
const sh=c=>cp.execSync(c,{cwd:T,shell:'/bin/bash'}).toString();
(async()=>{
 let [pc,ph]=await Promise.all([open('pc'),open('ph')]);
 await pc.getByText('Phone2').waitFor();await ph.getByText('PC2').waitFor();ok(true,'automatic discovery both ways');
 const yes=(p,n)=>p.locator('#dlg').getByRole('button',{name:n,exact:true}).click();
 // rejection
 await pc.getByRole('button',{name:'Pair',exact:true}).click();await ph.locator('#dlg p.code').waitFor();await pc.locator('#dlg p.code').waitFor();await yes(pc,'Yes, they match');await yes(ph,'No');
 await pc.locator('#notice').getByText('cancelled').waitFor();ok(await pc.evaluate(()=>!state.link&&!state.peers[0].paired),'saying No refuses the pairing');
 await pc.getByRole('button',{name:'Pair',exact:true}).click();await ph.locator('#dlg p.code').waitFor();await pc.locator('#dlg p.code').waitFor();await yes(ph,'Yes, they match');await yes(pc,'Yes, they match');
 await pc.waitForFunction(()=>state.link);await ph.waitForFunction(()=>state.link);
 // stranger
 const r=sh('ip netns exec pc ./atk 192.168.50.20:47810');ok(!r.includes('roots')&&!r.includes('path'),'unpaired device gets nothing: '+r.trim().slice(0,150));
 // path limits
 const get=(p,u)=>p.evaluate(async u=>{const r=await fetch(u);return r.status+' '+(await r.text()).slice(0,90)},u);
 for(const x of ['/etc/passwd',T+'ad-secret',T+'A/../ad-secret',T+'AB'])ok((await get(pc,'/api/raw?side=remote&path='+encodeURIComponent(x))).startsWith('400'),'outside shared folder refused '+x.replace(T,''));
 const post=(p,a,b)=>p.evaluate(async([a,b])=>{try{return await api(a,b)}catch(e){return 'E:'+e.message}},[a,b]);
 await post(pc,'delete',{side:'remote',paths:[T+'A']});await idle(pc);ok(fs.existsSync(T+'A/src/big.bin'),'cannot delete a whole drive');
 await post(pc,'transfer',{side:'remote',to:'remote',paths:[T+'A/src'],dir:T+'A/src',move:true});await idle(pc);await post(pc,'transfer',{side:'remote',to:'remote',paths:[T+'A/src'],dir:T+'A/src',move:false});await idle(pc);ok(fs.readdirSync(T+'A/src').join()=='big.bin','folder into itself refused');
 // UI server protection
 const base=sh('grep -o "http://[^/]*" pc.log').trim();
 const code=x=>sh(`ip netns exec pc curl -s -o /dev/null -w '%{http_code}' --noproxy '*' ${x}`);
 ok(code(base+'/api/events')=='403'&&code(base+'/?token=x')=='403'&&code(`-H 'Host: evil.com' ${base}/`)=='403','local interface needs its token');
 // cancel, then cut the network in the middle of a move
 let id=await post(pc,'transfer',{side:'remote',to:'local',paths:[T+'A/src/big.bin'],dir:T+'B/dst',move:true});await pc.waitForTimeout(700);await post(pc,'cancel',{job:id});await idle(pc);
 ok(await pc.evaluate(()=>state.jobs.at(-1).state)=='canceled'&&fs.readdirSync(T+'B/dst').length==0&&fs.existsSync(T+'A/src/big.bin'),'stop mid-move keeps original, leaves nothing behind');
 await post(pc,'transfer',{side:'remote',to:'local',paths:[T+'A/src/big.bin'],dir:T+'B/dst',move:true});await pc.waitForTimeout(700);sh("pkill -9 -f 'bin/db -headless -name Phone2'");await idle(pc);
 const j=await pc.evaluate(()=>state.jobs.at(-1));ok(j.state=='failed'&&fs.readdirSync(T+'B/dst').length==0&&fs.statSync(T+'A/src/big.bin').size==6e8,'other device dying mid-move keeps original: '+j.err);
 await pc.locator('#connect').waitFor();
 cp.spawn('bash',['-c',`ip netns exec ph ${S}/bin/db -headless -name Phone2 -data ${T}ad -temp ${T}at -roots ${T}A >ph.log 2>&1`],{cwd:T,detached:true,stdio:'ignore'}).unref();
 let t=Date.now();await pc.waitForFunction(()=>state.link,null,{timeout:30000});ok(true,'reconnects by itself in '+(Date.now()-t)+'ms, no code needed');
 await ph.b.close();ph=await open('ph');
 // temp copies
 await post(pc,'open',{side:'remote',path:T+'A/src/x.exe'}).then(r=>ok(String(r).includes('not opened'),'programs are not launched remotely'));
 // disconnect sticks
 await pc.locator('#disconnect').click();await pc.waitForTimeout(9000);ok(await pc.evaluate(()=>!state.link)&&await ph.evaluate(()=>!state.link),'Disconnect stays disconnected');
 await ph.getByRole('button',{name:'Connect',exact:true}).first().click();await ph.waitForFunction(()=>state.link);ok(true,'manual reconnect after that');
 await pc.b.close();await ph.b.close();process.exit(bad()?1:0)
})().catch(e=>{console.log('ERR',e.message);process.exit(1)});
