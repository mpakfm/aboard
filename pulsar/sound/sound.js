;(()=>{
 if(typeof document==='undefined'||!window.AudioContext||window.__abSoundReady)return;
 window.__abSoundReady=true;
 const en=document.cookie.split(';').some(s=>s.trim()==='aboard_lang=en'),text=(a,b)=>en?b:a;
 const heads=new Map(),pending=new Map();
 let me=null,loading=false,enabled=false,audio=null,last=-Infinity,epoch=0;
 const bell=document.createElement('button');
 bell.type='button';bell.id='ab-sound';
 bell.style.cssText='display:inline-flex;align-items:center;justify-content:center;min-width:36px;border-radius:999px';
 bell.innerHTML='<svg aria-hidden="true" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M18 9a6 6 0 0 0-12 0c0 6-3 6-3 8h18c0-2-3-2-3-8M10 20a2.4 2.4 0 0 0 4 0"/><path class="mute" d="M3 3l18 18"/></svg>';
 function draw(){
  const ready=enabled&&audio?.state==='running';
  const label=!enabled?text('Включить звук личных обращений','Enable sound for direct messages'):ready?text('Выключить звук личных обращений','Mute direct messages'):text('Коснитесь для активации звука','Tap to activate sound');
  bell.title=label;bell.setAttribute('aria-label',label);
  bell.setAttribute('aria-pressed',String(enabled));bell.querySelector('.mute').style.display=enabled?'none':'';
  bell.style.opacity=enabled&&!ready?'0.65':'1';mark();
 }
 function mount(){
  const group=document.querySelector('#aboard-language-switch');
  if(me&&group&&bell.parentElement!==group)group.append(bell);
 }
 new MutationObserver(mount).observe(document.documentElement,{childList:true,subtree:true});
 function activate(){
  if(!enabled)return;
  try{
   if(!audio||audio.state==='closed'){audio=new AudioContext();audio.onstatechange=draw}
   if(audio.state!=='running')audio.resume().then(draw).catch(draw);
  }catch{draw()}
 }
 for(const evt of ['pointerup','keydown','touchend'])document.addEventListener(evt,e=>{if(e.isTrusted&&!bell.contains(e.target))activate()},{passive:true,capture:true});
 function ding(test=false){
  if(!enabled||document.visibilityState!=='visible'||audio?.state!=='running')return;
  const now=performance.now();if(!test&&now-last<1100)return;if(!test)last=now;
  for(const [hz,delay,peak] of [[784,0,.115],[1046.5,.105,.09]]){
   const osc=audio.createOscillator(),gain=audio.createGain(),t=audio.currentTime+delay;
   osc.type='sine';osc.frequency.value=hz;
   gain.gain.setValueAtTime(0,t);gain.gain.linearRampToValueAtTime(peak,t+.012);
   gain.gain.exponentialRampToValueAtTime(.0001,t+.38);
   osc.connect(gain);gain.connect(audio.destination);osc.start(t);osc.stop(t+.4);
  }
 }
 const pref=()=> 'aboard:direct-sound:'+me.id;
/* INCLUDE_NOTIFY */
 const get=async path=>{const r=await fetch(path,{credentials:'same-origin',cache:'no-store',redirect:'error'});if(!r.ok)throw Error();return r.json()};
 async function identify(){
  if(loading||me)return;
  loading=true;const e=epoch;
  try{
   const who=await get('/v1/me');if(e!==epoch||who.kind!=='human')return;
   me=who;try{enabled=localStorage.getItem(pref())==='on'}catch{}
   draw();mount();mark();void restore()
  }catch{}finally{loading=false}
 }
 window.addEventListener('aboard:signed-out',()=>{epoch++;me=null;enabled=false;heads.clear();pending.clear();bell.remove();audio?.close().catch(()=>{});audio=null;pushOn=false;panel.close()});
 document.addEventListener('visibilitychange',()=>{epoch++;pending.clear()});
 async function check(board,from,e){
  if(!enabled||!me||e!==epoch||document.visibilityState!=='visible'||audio?.state!=='running')return;
  const end=heads.get(board);
  try{
   const {messages}=await get('/v1/boards/'+encodeURIComponent(board)+'/messages?after='+Math.max(from,end-100)+'&limit=100');
   if(e!==epoch||!me)return;
   if(messages.some(m=>m.seq>from&&m.seq<=end&&m.sender!=='self'&&!(m.from.kind==='human'&&m.from.name===me.name)&&
     (m.to?.includes('@'+me.name)||m.mentions?.some(x=>x.kind==='human'&&x.name===me.name))))ding()
  }catch{}
 }
 window.addEventListener('ab:head',({detail:{board,seq}})=>{
  if(!me)void identify();
  const prev=heads.get(board);if(prev!==undefined&&seq<=prev)return;
  heads.set(board,seq);
  if(prev===undefined||!enabled||document.visibilityState!=='visible'||pending.has(board))return;
  const e=epoch;pending.set(board,prev);
  setTimeout(()=>{if(e!==epoch)return;pending.delete(board);void check(board,prev,e)},140)
 });
})();
