;(()=>{
 if (!window.isSecureContext || !window.PublicKeyCredential || !navigator.credentials || window.top!==window.self) return;
 const en=document.cookie.split(';').some(x=>x.trim()==='aboard_lang=en'), t=(ru,eng)=>en?eng:ru;
 const post=async(path,body)=>{
  const r=await fetch('/passkeys/'+path,{method:'POST',credentials:'same-origin',redirect:'error',cache:'no-store',headers:{'Content-Type':'application/json','X-Aboard-Passkey':'1'},body:JSON.stringify(body)});
  if(!r.ok)throw new Error(String(r.status));
  return r.status===204?null:r.json()
 };
 const decode=x=>Uint8Array.from(atob(x.replace(/-/g,'+').replace(/_/g,'/')),c=>c.charCodeAt(0));
 const encode=b=>btoa(String.fromCharCode(...new Uint8Array(b))).replace(/\+/g,'-').replace(/\//g,'_').replace(/=+$/,'');
 function mount(){
  if(document.getElementById('pk-create'))return;
  const profile=document.querySelector('section[aria-labelledby="settings-profile"]');
  let field=document.querySelector('input[type=password][name=key]'),form=field?.form;
  if(profile){
   form=document.createElement('form');form.className='flex flex-col gap-3';form.method='post';form.onsubmit=e=>e.preventDefault();
   const title=document.createElement('h3');title.className='font-bold';title.textContent='Passkey';
   field=document.createElement('input');field.type='password';field.autocomplete='off';field.placeholder=t('Личный ключ Aboard','Personal Aboard key');
   field.setAttribute('aria-label',field.placeholder);field.className='w-full h-11 rounded-control border border-field-border bg-surface px-3 text-ink';
   form.append(title,field);profile.append(form);
  }
  if(!form)return;
  const msg=document.createElement('p');msg.setAttribute('role','status');msg.className='text-meta text-muted';
  const btn=(id,label)=>{let b=document.createElement('button');b.type='button';b.id=id;b.className='h-11 w-full rounded-control border border-field-border bg-surface px-3.5 text-body font-bold';b.textContent=label;return b};
  const login=btn('pk-signin',t('Войти с Passkey','Sign in with a passkey'));
  const enroll=btn('pk-create',t('Создать Passkey','Create a passkey'));
  const hint=document.createElement('p');hint.className='text-meta text-muted';
  hint.textContent=t('Впервые на этом устройстве? Для создания Passkey введите личный ключ Aboard выше.','First time? Enter your personal Aboard access key above to create a passkey.');
  if(profile){form.append(hint,enroll,msg)}else{form.prepend(login,msg);form.append(hint,enroll)}
  const submit=form.querySelector('button[type=submit]')||enroll;
  async function run(create){
   if(login.disabled)return;
   if(create&&!field.value.trim()){field.focus();msg.textContent=t('Введите личный ключ доступа.','Enter your access key.');return}
   login.disabled=enroll.disabled=submit.disabled=true;
   msg.textContent=t('Подтвердите действие на устройстве…','Confirm on your device…');
   try{
    const req=create?{key:field.value.trim()}:{};
    field.value='';
    const {publicKey:p}=await post(create?'register':'login',req);
    p.challenge=decode(p.challenge);p.timeout=90000;
    if(create)p.user.id=decode(p.user.id);
    for(const c of [...(p.excludeCredentials||[]),...(p.allowCredentials||[])])c.id=decode(c.id);
    const credential=await navigator.credentials[create?'create':'get']({publicKey:p});
    const res=credential.response,response={};
    for(const name of ['clientDataJSON','attestationObject','authenticatorData','signature','userHandle'])if(res[name])response[name]=encode(res[name]);
    if(res.getTransports)response.transports=res.getTransports();
    await post('finish',{id:credential.id,rawId:encode(credential.rawId),type:credential.type,response,clientExtensionResults:credential.getClientExtensionResults()});
    if(profile){msg.textContent=t('Passkey создан. При следующем входе выберите «Войти с Passkey».','Passkey created. Use it next time you sign in.');enroll.disabled=false;login.disabled=false}else location.reload();
   }catch(e){
    msg.textContent=e.name==='NotAllowedError'?t('Отменено или Passkey недоступен. Можно войти по ключу.','Cancelled or unavailable. You can use your access key.'):
     e.name==='InvalidStateError'?t('Passkey уже создан. Выберите вход.','Passkey already registered. Choose sign in.'):
     e.message==='429'?t('Слишком много попыток. Подождите минуту.','Too many attempts. Wait a minute.'):
     t('Не удалось подтвердить Passkey. Проверьте личный ключ или войдите обычным способом.','Passkey failed. Check your access key or sign in normally.');
    login.disabled=enroll.disabled=submit.disabled=false;
   }
  }
  login.onclick=()=>run(false);enroll.onclick=()=>run(true);
 }
 new MutationObserver(mount).observe(document.documentElement,{childList:true,subtree:true});mount();
})();
