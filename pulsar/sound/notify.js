 let pushOn=false,hidePreview=false,restoreFailed=false;
 const modeKey=()=>pref()+':push';
 const supported=()=>('serviceWorker' in navigator&&'PushManager' in window&&'Notification' in window);
 const panel=document.createElement('dialog');
 panel.id='ab-notice-panel';panel.setAttribute('aria-labelledby','ab-notice-heading');
 panel.style.cssText='margin:auto;padding:20px;max-width:min(360px,92vw);max-height:88dvh;overflow:auto;background:var(--surface,Canvas);color:var(--ink,CanvasText);border:1px solid var(--rule,GrayText);border-radius:18px;box-shadow:0 12px 64px #0004';
 const style=document.createElement('style');style.textContent='#ab-notice-panel::backdrop{background:#0005}#ab-notice-panel button{display:block;width:100%;padding:11px 9px;border-radius:10px;border:1px solid var(--rule,GrayText);text-align:left;margin-top:8px;cursor:pointer;min-height:44px}#ab-notice-panel button[aria-pressed=true]{background:var(--selected,ButtonFace);font-weight:bold}#ab-notice-panel button[aria-pressed=true]::before{content:"✓ "}#ab-notice-panel [disabled]{opacity:.55}';document.head.append(style);
 function el(tag,caption){const v=document.createElement(tag);v.textContent=caption;panel.append(v);return v}
 const title=el('h2',text('Личные обращения','Direct messages'));title.id='ab-notice-heading';title.style.cssText='font-size:19px;font-weight:700';
 const hint=el('p',text('Сообщения вам и упоминания во всех комнатах. Имя и начало сообщения могут быть видны на экране блокировки.','Direct messages and mentions in all rooms. The sender and preview may appear on the lock screen.'));hint.style.cssText='font-size:14px;line-height:1.45;margin:9px 0 15px';
 const pushBtn=el('button',text('Уведомления с текстом','Notifications with previews'));
 const hiddenBtn=el('button',text('Скрывать имя и текст','Hide sender and message'));
 const soundBtn=el('button',text('Звук только в открытом приложении','Sound only while open'));
 const offBtn=el('button',text('Выключить','Turn off'));
 const info=el('p','');info.setAttribute('role','status');info.style.cssText='font-size:14px;line-height:1.45;margin-top:12px';
 const close=el('button',text('Закрыть','Close'));close.style.textAlign='center';close.onclick=()=>panel.close();
 const savedMode=()=>{try{return localStorage.getItem(modeKey())}catch{return null}};
 const readyPush=()=>['on','hidden'].includes(savedMode());
 function mark(){
  pushBtn.setAttribute('aria-pressed',String(pushOn&&!hidePreview));
  hiddenBtn.setAttribute('aria-pressed',String(pushOn&&hidePreview));
  soundBtn.setAttribute('aria-pressed',String(enabled&&!pushOn));offBtn.setAttribute('aria-pressed',String(!enabled&&!pushOn));
  bell.setAttribute('aria-pressed',String(enabled||pushOn));bell.querySelector('.mute').style.display=enabled||pushOn?'none':'';
  bell.title=text('Настроить уведомления','Notification settings');bell.setAttribute('aria-label',bell.title);
 }
 async function registration(){await navigator.serviceWorker.register('/aboard-notify.js',{scope:'/'});return navigator.serviceWorker.ready}
 async function updateDevice(method,sub,hidden=false){
  const session=await get('/v1/me/browser-session');if(!me||session.person.id!==me.id)throw Error('session');
  const body=JSON.stringify(method==='POST'?{...sub.toJSON(),hidePreview:hidden}:sub);
  const r=await fetch('/notify/device',{method,credentials:'same-origin',redirect:'error',headers:{'Content-Type':'application/json','X-Aboard-CSRF':session.csrf_token},body});
  if(!r.ok)throw Error('HTTP '+r.status)
 }
 function remember(push,sound,hidden=false){
  pushOn=push;hidePreview=hidden;enabled=sound;restoreFailed=false;epoch++;pending.clear();
  try{localStorage.setItem(modeKey(),push?(hidden?'hidden':'on'):'off');localStorage.setItem(pref(),sound?'on':'off')}catch{}
  draw();mark()
 }
 async function restore(){
  if(!readyPush()||!supported()||Notification.permission!=='granted')return;
  try{
   const reg=await registration(),sub=await reg.pushManager.getSubscription();
   if(!sub)throw Error();
   const hidden=savedMode()==='hidden';
   await updateDevice('POST',sub,hidden);remember(true,false,hidden)
  }catch{restoreFailed=true}
 }
 let busy=false;
 function lock(flag){busy=flag;for(const b of [offBtn,pushBtn,hiddenBtn,soundBtn])b.disabled=flag}
 function status(){
  if(!supported())return text('Для фоновых уведомлений откройте приложение с главного экрана в поддерживаемом браузере.','For push, open the installed app in a supported browser.');
  if(Notification.permission==='denied')return text('Уведомления запрещены. Разрешите их для Aboard в настройках браузера и телефона.','Allow notifications for Aboard in your browser and system settings.');
  if(restoreFailed)return text('Для обновления подписки выберите уведомления с текстом или без него.','To renew, choose notifications with or without previews.');
  return text('Громкость уведомлений на заблокированном экране задаёт телефон.','Lock screen alert volume is set by your device.')
 }
 bell.onclick=()=>{if(!me)return;if(!panel.isConnected)document.body.append(panel);mark();if(!busy)info.textContent=status();panel.showModal()};
 pushBtn.onclick=()=>enablePush(false);
 hiddenBtn.onclick=()=>enablePush(true);
 async function enablePush(hidden){
  if(!supported()||Notification.permission==='denied'){info.textContent=status();return}
  lock(true);info.textContent=text('Подключаем уведомления…','Setting up notifications…');
  try{
   if(await Notification.requestPermission()!=='granted'){info.textContent=status();return}
   const [reg,config]=await Promise.all([registration(),get('/notify/device')]);
   const bin=config.publicKey.replace(/-/g,'+').replace(/_/g,'/');
   const applicationServerKey=Uint8Array.from(atob(bin),ch=>ch.charCodeAt(0));
   let sub=await reg.pushManager.getSubscription();
   if(!sub)sub=await reg.pushManager.subscribe({userVisibleOnly:true,applicationServerKey});
   await updateDevice('POST',sub,hidden);remember(true,false,hidden);
   info.textContent=text('Уведомления включены. Проверьте сигнал на телефоне.','Notifications on. Check your device for a test notification.');
   await reg.showNotification('Aboard',{body:text('Уведомления включены','Notifications enabled'),tag:'aboard-test',icon:'/icon-192.png',silent:false})
  }catch{info.textContent=text('Не удалось включить уведомления. Проверьте разрешения и соединение.','Unable to enable push. Check permissions and connection.')}finally{lock(false)}
 };
 async function local(sound){
  lock(true);
  try{
   if(sound){enabled=true;activate();if(audio){await audio.resume();ding(true)}}
   if(supported()&&(pushOn||readyPush())){
    const reg=await navigator.serviceWorker.getRegistration('/'),sub=await reg?.pushManager.getSubscription();
    if(sub){await updateDevice('DELETE',sub);await sub.unsubscribe()}
   }
   remember(false,sound);info.textContent=sound?text('Звук включён. После перезапуска коснитесь экрана.','Sound enabled. Tap the page after reopening.'):text('Уведомления выключены.','Notifications off.')
  }catch{enabled=false;info.textContent=text('Не удалось изменить настройку. Попробуйте ещё раз.','Unable to change settings. Try again.')}finally{lock(false)}
 }
 soundBtn.onclick=()=>local(true);offBtn.onclick=()=>local(false);
