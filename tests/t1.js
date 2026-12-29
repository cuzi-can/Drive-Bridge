const {open,ok,bad,idle,P,W,S}=require('./lib');const fs=require('fs');
(async()=>{
 const [pc,ph]=await Promise.all([open('pc',{viewport:{width:1240,height:800}}),open('ph',{viewport:{width:400,height:820},hasTouch:true,isMobile:true})]);
 await pc.locator('summary').click();await pc.locator('#addr').fill('192.168.50.20');
 await ph.screenshot({path:S+'/t/s-connect.png'});
 await pc.locator('#byaddr button').click();
 await Promise.all([pc,ph].map(p=>p.locator('#dlg p.code').waitFor()));
 const c=await Promise.all([pc,ph].map(p=>p.locator('#dlg p').textContent()));ok(c[0]==c[1]&&/^\d{3} \d{3}$/.test(c[0]),'same code '+c);
 await ph.screenshot({path:S+'/t/s-code.png'});
 await pc.getByRole('button',{name:'Yes, they match'}).click();await pc.waitForTimeout(400);
 ok(await pc.evaluate(()=>!state.link),'not linked until both agree');
 await ph.getByRole('button',{name:'Yes, they match'}).click();
 await Promise.all([pc,ph].map(p=>p.waitForFunction(()=>state.link)));ok(true,'linked');
 const R=pc.locator('.pane').nth(1),L=pc.locator('.pane').nth(0);
 const into=async(pane,...names)=>{for(const n of names)await pane.locator('.go',{hasText:n}).first().click()};
 const pick=(pane,n)=>pane.getByLabel('Select '+n,{exact:true}).check();
 const yes=(p,n)=>p.locator('#dlg').getByRole('button',{name:n,exact:true}).click();
 await into(L,'(C:)','test','Videos');await into(R,'Internal storage','DCIM','Camera');
 await R.getByText('IMG_1.jpg').waitFor();await pc.screenshot({path:S+'/t/s-pc.png'});
 // preview image + video from phone on PC
 await into(R,'IMG_1.jpg');await pc.waitForFunction(()=>document.querySelector('#vbody img')?.naturalWidth==1600);ok(true,'phone picture shown on PC');
 await pc.locator('#vclose').click();await into(R,'beach.webm');
 await pc.waitForFunction(()=>document.querySelector('video')?.currentTime>0.5);
 let t=Date.now();await pc.evaluate(()=>{document.querySelector('video').currentTime=35});await pc.waitForFunction(()=>{const v=document.querySelector('video');return v.currentTime>35.3&&!v.seeking});ok(true,'phone video plays on PC, skip took '+(Date.now()-t)+'ms');
 await pc.screenshot({path:S+'/t/s-video.png'});await pc.locator('#vclose').click();
 // PC video on phone
 const H=ph.locator('.pane').nth(1);await into(H,'(C:)','test');await ph.screenshot({path:S+'/t/s-phone.png'});await into(H,'Videos','party.webm');
 await ph.waitForFunction(()=>document.querySelector('video')?.currentTime>0.3);ok(true,'PC video plays on phone');
 ok(await ph.evaluate(()=>goBack())&&await ph.locator('#viewer').isHidden(),'back button closes preview');
 // move phone->PC
 await pick(R,'IMG_1.jpg');await pick(R,'IMG_2.jpg');await R.getByRole('button',{name:'Move to this PC'}).click();await pc.screenshot({path:S+'/t/s-move.png'});await yes(pc,'Move');await idle(pc);
 ok(fs.existsSync(W+'Videos/IMG_1.jpg')&&!fs.existsSync(P+'DCIM/Camera/IMG_1.jpg')&&fs.readFileSync(W+'Videos/IMG_2.jpg').equals(fs.readFileSync(S+'/t/a.jpg')),'move phone to PC, original gone, bytes equal');
 // folder with odd names -> PC, moved
 await R.locator('.crumbs button').nth(1).click();await pick(R,'Trip 2026');await R.getByRole('button',{name:'Move to this PC'}).click();await yes(pc,'Move');await idle(pc);
 const T=W+'Videos/Trip 2026/';ok(fs.existsSync(T+'day_ one/note_.txt')&&fs.existsSync(T+'day_ one/deep/ünï 日本.txt')&&fs.statSync(T+'empty.txt').size==0&&!fs.existsSync(P+'Trip 2026'),'folder moved, illegal names fixed, source removed');
 // copy from phone UI: PC->phone twice => (1)
 const D=ph.locator('.pane').nth(0);await ph.locator('#tabs button').nth(0).click();await into(D,'Internal storage','Download');
 await ph.locator('#tabs button').nth(1).click();
 for(let i=0;i<2;i++){await pick(H,'party.webm');await H.getByRole('button',{name:'Copy to this phone'}).click();await yes(ph,'Copy');await idle(ph);}
 ok(fs.existsSync(P+'Download/party.webm')&&fs.existsSync(P+'Download/party (1).webm')&&fs.existsSync(W+'Videos/party.webm'),'copy PC to phone, duplicate gets (1)');
 // move within PC by phone with cut/paste
 await pick(H,'party.webm');await H.getByRole('button',{name:'Cut'}).click();await H.locator('.crumbs button',{hasText:'test'}).click();await into(H,'Docs');await H.getByRole('button',{name:'Paste here'}).click();await idle(ph);
 ok(fs.existsSync(W+'Docs/party.webm')&&!fs.existsSync(W+'Videos/party.webm'),'phone moves a file between PC folders');
 // delete on PC from phone, big folder paging
 await H.getByLabel('Filter').fill('report');await pick(H,'report.txt');await H.getByRole('button',{name:'Delete'}).click();await ph.screenshot({path:S+'/t/s-del.png'});await yes(ph,'Delete');await idle(ph);
 ok(!fs.existsSync(W+'Docs/report.txt')&&fs.existsSync(W+'Docs/keep.txt'),'phone deletes a PC file, others stay');
 // rename + new folder on phone from PC
 await R.locator('.crumbs button').nth(1).click();await R.getByRole('button',{name:'+ Folder'}).click();await pc.locator('#dlg input').fill('Made by PC');await yes(pc,'Create');await pick(R,'Made by PC');await R.getByRole('button',{name:'Rename'}).click();await pc.locator('#dlg input').fill('Renamed');await yes(pc,'Rename');await R.getByText('Renamed').waitFor();ok(fs.existsSync(P+'Renamed'),'new folder and rename');
 // delete phone folder from PC
 await pick(R,'Renamed');await R.getByRole('button',{name:'Delete'}).click();await yes(pc,'Delete');await idle(pc);ok(!fs.existsSync(P+'Renamed'),'PC deletes on phone');
 // big file speed, preview while copying
 await into(R,'Download');await pick(R,'big.bin');await R.getByRole('button',{name:'Copy to this PC'}).click();await yes(pc,'Copy');t=Date.now();await pc.waitForTimeout(900);await pc.screenshot({path:S+'/t/s-job.png'});await idle(pc);
 ok(fs.statSync(W+'Videos/big.bin').size==6e8,'600 MB copied in '+(Date.now()-t)/1000+'s');
 console.log(await pc.evaluate(()=>state.jobs.filter(j=>j.err)));
 await pc.b.close();await ph.b.close();process.exit(bad()?1:0)
})().catch(e=>{console.log('ERR',e.message);process.exit(1)});
