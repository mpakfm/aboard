const {test} = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');

function worker(language = 'ru') {
  const handlers = {}, shown = [], opened = [];
  const self = {
    addEventListener(type, cb) { handlers[type] = cb; },
    navigator: { language },
    registration: { async showNotification(title, options) { shown.push({title, ...options}); } },
    clients: { async openWindow(path) { opened.push(path); } },
  };
  vm.runInNewContext(fs.readFileSync(__dirname + '/notify-sw.js', 'utf8'), {self, URLSearchParams});
  function dispatch(type, event) {
    let promise;
    handlers[type]({...event, waitUntil(p) { promise = p; }});
    return promise;
  }
  return {
    shown, opened,
    push: value => dispatch('push', {data: {json: () => JSON.parse(value)}}),
    click: data => dispatch('notificationclick', {notification: {data, close(){}}}),
  };
}

const item = {v:1, board:'demo', message:'msg_01J00000000000000000000000', seq:57, sender:'writer', preview:'Проверяю выпуск…'};

test('a preview opens only its message and never puts the text in the URL or click data', async () => {
  const w = worker();
  await w.push(JSON.stringify(item));
  await w.push(JSON.stringify({...item, message:item.message.slice(0,-1)+'1', seq:58}));
  const [a,b] = w.shown;
  assert.equal(a.body,'@writer: Проверяю выпуск…');
  assert.notEqual(a.tag,b.tag);
  assert.equal(JSON.stringify(a.data).includes('Проверяю'),false);
  assert.equal(w.opened.length,0);
  await w.click(a.data);
  assert.deepEqual(w.opened,['/?board=demo&message='+item.message+'&seq=57&from=push']);
});

test('hidden previews keep the destination, older and invalid payloads fall back safely', async () => {
  const w = worker('en');
  const {board, message, seq, v} = item;
  await w.push(JSON.stringify({board, message, seq, v}));
  assert.equal(w.shown[0].body,'You have a new message');
  await w.click(w.shown[0].data);
  assert.match(w.opened[0],/board=demo/);
  for (const raw of ['direct','null','{}',JSON.stringify({...item,board:'//other.example'}),JSON.stringify({...item,seq:1.2})]) {
    await w.push(raw);
    const n = w.shown.at(-1);
    assert.equal(n.body,'You have a new message');
    await w.click(n.data);
    assert.equal(w.opened.at(-1),'/');
  }
  await w.click({url:'https://other.example', ...item, message:'../other'});
  assert.equal(w.opened.at(-1),'/');
});
