const {chromium}=require('playwright');const cp=require('child_process'),fs=require('fs');const S=process.env.S;
const adb=(...a)=>cp.execFileSync(S+'/sdk/platform-tools/adb',a,{env:{...process.env,HOME:S},timeout:40000,maxBuffer:3e7});
const shot=n=>fs.writeFileSync(S+`/t/${n}.png`,adb('exec-out','screencap','-p'));const ls=p=>{try{return adb('shell','ls',p).toString().trim()}catch(e){return ''}};
const ok=(c,m)=>console.log((c?'ok   ':'FAIL ')+m);
(async()=>{const b=await chromium.launch({args:['--no-proxy-server']});const p=await b.newPage();p.setDefaultTimeout(40000);await p.goto(fs.readFileSync(S+'/t/emu-pc.log','utf8').match(/UI (\S+)/)[1]);
const post=(a,x)=>p.evaluate(async([a,x])=>{try{return await api(a,x)}catch(e){return 'E:'+e.message}},[a,x]);
const idle=async()=>{await p.waitForTimeout(500);await p.waitForFunction(()=>!state.jobs.some(j=>j.state=='running'));return p.evaluate(()=>state.jobs.at(-1).state+' '+state.jobs.at(-1).err)};
if(!await p.evaluate(()=>!!(state&&state.link))){await post('connect',{addr:'127.0.0.1:47811'});await p.locator('#dlg p.code').waitFor();await p.waitForTimeout(3000);shot('e3');console.log('code',await p.locator('#dlg p').textContent());
await p.locator('#dlg .yes').click();
// tap the phone's own confirm button, right side of the dialog
for(const y of [735,750,720,765,705]){adb('shell','input','tap','500',''+y);await p.waitForTimeout(2500);if(await p.evaluate(()=>!!state.link))break}}
await p.waitForFunction(()=>state.link);ok(true,'paired with Android by tapping on the phone');await p.waitForTimeout(3000);shot('e4');
const R=p.locator('.pane').nth(1);const D='/storage/emulated/0/';
await R.locator('.go').first().click();await R.locator('.go',{hasText:'DCIM'}).click();await R.getByText('a.jpg').waitFor();await p.waitForFunction(()=>document.querySelector('.pic img')?.naturalWidth>0);ok(true,'phone thumbnail on PC');
await R.locator('.go',{hasText:'a.jpg'}).click();await p.waitForFunction(()=>document.querySelector('#vbody img')?.naturalWidth==1600);ok(true,'phone photo on PC');
await p.evaluate(()=>{closeView()});
await post('transfer',{side:'remote',to:'local',paths:[D+'DCIM/a.jpg'],dir:S_B,move:true}.dir?{side:'remote',to:'local',paths:[D+'DCIM/a.jpg'],dir:S_B,move:true}:0);ok(/^done/.test(await idle())&&fs.readFileSync(S+'/t/B/a.jpg').equals(fs.readFileSync(S+'/t/a.jpg'))&&!ls('/sdcard/DCIM').includes('a.jpg'),'move Android to PC');
await post('transfer',{side:'local',to:'remote',paths:[S_B+'/a.jpg'],dir:D+'Download',move:false});ok(/^done/.test(await idle())&&ls('/sdcard/Download').includes('a.jpg'),'copy PC to Android');
await p.waitForTimeout(4000);console.log('gallery knows it:',adb('shell','content','query','--uri','content://media/external/images/media','--projection','_display_name').toString().trim().slice(0,120));
await post('delete',{side:'remote',paths:[D+'Movies/v.webm']});ok(/^done/.test(await idle())&&!ls('/sdcard/Movies').includes('v.webm'),'delete on Android');
shot('e5');adb('shell','input','keyevent','HOME');await p.waitForTimeout(8000);ok(await p.evaluate(async()=>{const r=await fetch('/api/roots?side=remote');return r.ok}),'still reachable with the phone app in the background');
console.log(adb('logcat','-d','-s','AndroidRuntime:E','DriveBridge:V').toString().split('\n').slice(-4).join('\n'));await b.close()
})().catch(e=>{console.log('ERR',e.message);shot('e9');process.exit(1)});
const S_B=S+'/t/B';
