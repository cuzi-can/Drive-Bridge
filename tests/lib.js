const {chromium}=require('playwright');const fs=require('fs');const S='/path/to/scratch';
exports.S=S;exports.P=S+'/t/phone/';exports.W=S+'/wh/.wine/drive_c/test/';
const real=chromium.executablePath();
for(const n of ['pc','ph'])fs.writeFileSync(S+'/t/chr-'+n,'#!/bin/bash\nexec ip netns exec '+n+' '+real+' "$@"\n',{mode:0o755});
exports.url=n=>fs.readFileSync(S+'/t/'+n+'.log','utf8').match(/UI (\S+)/)[1];
exports.open=async(n,opt)=>{const b=await chromium.launch({executablePath:S+'/t/chr-'+n,args:['--no-sandbox','--no-proxy-server'],env:{...process.env,HTTPS_PROXY:'',HTTP_PROXY:'',https_proxy:'',http_proxy:''}});const p=await b.newPage(opt);p.on('pageerror',e=>console.log('PAGEERROR',n,e.message));p.on('console',m=>{if(m.type()=='error')console.log('CONSOLE',n,m.text())});p.setDefaultTimeout(15000);await p.goto(exports.url(n));p.b=b;return p};
let bad=0;exports.ok=(c,m)=>{console.log((c?'ok   ':'FAIL ')+m);if(!c)bad++};exports.bad=()=>bad;
exports.idle=async p=>{await p.waitForTimeout(500);await p.waitForFunction(()=>!state.jobs.some(j=>j.state=='running'),null,{timeout:50000})};
