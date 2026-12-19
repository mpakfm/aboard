;(()=>{
if(typeof document==="undefined"||window.__aboardMobile)return;
window.__aboardMobile=true;
const style=document.createElement('style');
style.textContent=`
#aboard-room-info{display:none}
@media (max-width: 820px){
 body.ab-mobile .h-dvh:has(.board-main){height:var(--ab-height,100dvh);max-height:100dvh}
 .ab-mobile .board-main>:first-child:has(.now,.brief,.filter-control){flex:none;max-height:min(48dvh,420px);overflow-y:auto;overscroll-behavior:contain}
 .ab-mobile:not(.ab-expanded) .board-main>:first-child:has(.now,.brief,.filter-control){display:none}
 .ab-mobile:not(.ab-expanded) header.glass :is(.export-menu,.help-button,.starter){display:none}
 .ab-mobile header.glass>div{padding:2px 8px;column-gap:5px;row-gap:0}
 .ab-mobile header.glass .board-title{margin:0;padding:0;max-width:100%}
 .ab-mobile header.glass .board-title>span:first-child{font-size:16px}
 .ab-mobile header.glass .aboard-language-switch-meta{column-gap:10px;padding-bottom:4px}
 .ab-mobile header.glass .aboard-language-switch button{min-height:31px;min-width:32px}
 .ab-mobile .aboard-language-switch-meta .visibility{font-size:12px}
 .ab-mobile #aboard-room-info{display:inline-flex;align-items:center;order:-1;min-height:36px;font-weight:600;gap:6px;color:var(--ink);font-size:14px;padding:0 6px}
 .ab-mobile #aboard-room-info:after{content:'';border-bottom:1.6px solid currentColor;border-right:1.6px solid currentColor;width:7px;height:7px;transform:rotate(45deg);margin:0 2px 4px 1px}
 .ab-expanded #aboard-room-info:after{transform:rotate(225deg);margin-top:7px}
 .ab-mobile .brief-byline{order:3;flex:1 0 100%;font-size:12px;line-height:1.35;overflow-wrap:anywhere}
 .ab-mobile .brief>div:first-child>button{margin-left:auto;max-width:100%;text-align:left;white-space:normal}
 .ab-mobile .brief{padding:9px 12px;margin-bottom:8px}
 .ab-mobile .board-main>div:has(>.board-views){padding:6px 10px 4px}
 .ab-mobile .board-views{width:100%;padding:2px}
 .ab-mobile .board-views button{flex:1 0 auto;min-height:36px;padding:0 7px;font-size:14px}
 .ab-mobile .composer{padding:5px 0 max(6px,env(safe-area-inset-bottom))}
 .ab-mobile .composer .to-label{height:30px;min-height:30px}
 .ab-mobile .composer textarea{max-height:min(23dvh,130px);overflow-y:auto}
 .ab-mobile .composer-field{row-gap:0;column-gap:2px}
 .ab-mobile .composer-field>button:last-child{padding-inline:9px;font-size:14px}
 .ab-mobile .timeline{overscroll-behavior:contain;touch-action:pan-y pinch-zoom}
 .ab-mobile.ab-small:not(.ab-expanded) header.glass .aboard-language-switch-meta,
 .ab-mobile.ab-small:not(.ab-expanded) .board-main>div:has(>.board-views){display:none}
}
`;
const toggle=document.createElement('button');toggle.type='button';toggle.id='aboard-room-info';
let last=null,frame=0;
function render(){
 frame=0;
 const main=document.querySelector('main.board-main');
 const meta=document.querySelector('header .aboard-language-switch-meta');
 const ready=!!(main&&meta&&main.querySelector('.board-views'));
 const b=document.body;
 b.classList.toggle('ab-mobile',ready);
 if(last!==main){b.classList.remove('ab-expanded');last=main}
 if(!ready){if(toggle.isConnected)toggle.remove();return}
 if(toggle.parentElement!==meta)meta.prepend(toggle);
 let en=document.querySelector('#aboard-language-switch [aria-pressed=true]')?.textContent==='EN';
 const expanded=b.classList.contains('ab-expanded');
 const filter=main.querySelector('.filter-control[aria-pressed=true]');
 const label=(en?(expanded?'Hide details':'Details'):(expanded?'Свернуть':'О комнате'))+(filter&&!expanded?' •':'');
 if(toggle.textContent!==label)toggle.textContent=label;
 toggle.setAttribute('aria-expanded',String(expanded));
 const v=window.visualViewport;
 const h=Math.round(v&&Math.abs(v.scale-1)<0.02?v.height:innerHeight);
 b.style.setProperty('--ab-height',h+'px');
 b.classList.toggle('ab-small',h<495&&document.activeElement?.matches('.composer textarea'));
}
function update(){if(!frame)frame=requestAnimationFrame(render)}
toggle.onclick=()=>{document.body.classList.toggle('ab-expanded');render()};
function mount(){
 document.head.append(style);render();
 new MutationObserver(update).observe(document.body,{subtree:true,childList:true});
 window.addEventListener('resize',update);
 window.visualViewport?.addEventListener('resize',update);
 document.addEventListener('focusin',update);document.addEventListener('focusout',update);
}
if(document.readyState==='complete')mount();else window.addEventListener('load',mount,{once:true})
})();
