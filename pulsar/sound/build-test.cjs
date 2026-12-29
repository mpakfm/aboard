const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const {spawnSync} = require('node:child_process');

test('restores opted-in push after formatting changes in both languages', async t => {
  const root = fs.mkdtempSync(path.join(require('node:os').tmpdir(), 'aboard-build-'));
  t.after(() => fs.rmSync(root, {recursive:true, force:true}));
  const dir = path.join(root, 'sound');
  fs.mkdirSync(dir);
  for (const file of ['build.py','notify.js','sound.js'])
    fs.copyFileSync(path.join(__dirname,file),path.join(dir,file));
  const source = path.join(dir,'sound.js');
  const js = fs.readFileSync(source,'utf8');
  fs.writeFileSync(source,js.replace('draw();mount()', 'draw(); mount()'));
  const langs = ['ru','en'];
  for (const lang of langs)
    fs.writeFileSync(path.join(root,lang+'.js'),'if(false){e.head(t.board,t.seq,t.board_id)}');
  const build = () => spawnSync('python3',['-O',path.join(dir,'build.py')],{encoding:'utf8'});
  const result = build();
  assert.equal(result.status,0,result.stderr);
  for (const lang of langs) for (const mode of ['on','hidden']) {
    const listeners = {}, posts = [];
    const el = () => ({style:{},append(){},setAttribute(){},querySelector:el});
    const context = {
      AudioContext:class {}, MutationObserver:class {observe(){}},
      addEventListener(name,fn){listeners[name]=fn},
      document:{cookie:'aboard_lang='+lang,head:el(),createElement:el,querySelector:()=>null,addEventListener(){}},
      localStorage:{getItem:k=>k==='aboard:direct-sound:test:push'?mode:'off',setItem(){}},
      Notification:{permission:'granted'},PushManager:class {},
      navigator:{serviceWorker:{register:async()=>{},ready:{pushManager:{getSubscription:async()=>({toJSON:()=>({endpoint:'test'})})}}}},
      fetch:async(url,options)=>{
        if(url==='/notify/device') posts.push([options.method,options.body]);
        return {ok:true,json:async()=>url==='/v1/me'?{kind:'human',id:'test'}:{person:{id:'test'}}};
      }
    };
    context.window = context;
    vm.runInNewContext(fs.readFileSync(path.join(dir,lang+'.js'),'utf8'),context);
    listeners['ab:head']({detail:{board:'demo',seq:1}});
    await new Promise(resolve=>setImmediate(resolve));
    const body = JSON.stringify({endpoint:'test',hidePreview:mode==='hidden'});
    assert.deepEqual(posts,[['POST',body]],lang);
  }
  const ru = path.join(dir,'ru.js');
  fs.writeFileSync(ru,'previous');
  fs.writeFileSync(path.join(root,'en.js'),'');
  assert.match(build().stderr,/en.js: expected one.*found 0/);
  assert.equal(fs.readFileSync(ru,'utf8'),'previous');
  fs.writeFileSync(source,js+'\n/* INCLUDE_NOTIFY */\n');
  assert.match(build().stderr,/sound.js: expected one.*found 2/);
});
