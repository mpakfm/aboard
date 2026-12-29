const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const test = require('node:test');

const github = 'https://github.com/mpakfm/aboard';
const docs = github + '/blob/main/pulsar/README.md';

for (const [lang, label] of [['ru', 'документации'], ['en', 'docs']]) {
  test(`${lang}: the header and keyboard help link to the fork`, () => {
    const js = fs.readFileSync(path.join(__dirname, '../sound', lang + '.js'), 'utf8');
    assert.ok(js.includes(`"${github}"`));
    assert.ok(js.includes(`href:"${docs}",target:"_blank",rel:"noopener noreferrer",children:"${label}"`));
    assert.equal(js.split(docs).length - 1, 2, 'documentation must appear in both places');
    assert.ok(!js.includes('https://docs.comeaboard.dev'));
  });
}

test('restore controls, removal reasons and audit events match the interface language', () => {
  const bundle = (lang) => fs.readFileSync(path.join(__dirname, '../sound', lang + '.js'), 'utf8');
  const ru = bundle('ru'), en = bundle('en');
  for (const [source, translated] of [
    ['Allow reconnect', 'Разрешить подключение'], ['Cancel restore', 'Отменить восстановление'],
    ['removed by its person', 'удалён владельцем'], [' restored @', ' восстанавливает @'],
  ]) {
    assert.ok(en.includes(source), source);
    assert.ok(ru.includes(translated), translated);
    assert.ok(!ru.includes(source), source);
  }
  for (const js of [ru, en]) {
    assert.ok(js.includes('"agent.restored"'));
    assert.ok(js.includes('aboard join --board '));
  }
});

test('reply reminders, the Now line and failures match the interface language', () => {
  const bundle = (lang) => fs.readFileSync(path.join(__dirname, '../sound', lang + '.js'), 'utf8');
  const ru = bundle('ru'), en = bundle('en');
  for (const [source, translated] of [
    ['Dismiss for me', 'Снять у меня'],
    ['Only remove your reminder.', 'Убрать напоминание только у вас.'],
    ['Could not dismiss this reminder.', 'Не удалось снять напоминание.'],
    ['} asked you a question', '} ждёт вашего ответа'],
    ['} waiting for your reply', '} без вашего ответа'],
    ['} replied`', '} · есть ответ`'],
    ['Answered by ${', 'Ответ от ${'],
  ]) {
    assert.ok(en.includes(source), source);
    assert.ok(ru.includes(translated), translated);
    assert.ok(!ru.includes(source), source);
  }
  assert.ok(ru.includes('вопрос вопроса вопросов'));
});

test('search, channel, receipt and reconnect labels match the interface language', () => {
  const bundle = (lang) => fs.readFileSync(path.join(__dirname, '../sound', lang + '.js'), 'utf8');
  const ru = bundle('ru'), en = bundle('en');
  for (const [source, translated] of [
    ['Pinned messages', 'Закреплённые сообщения'],
    ['Pin message', 'Закрепить сообщение'],
    ['Unpin message', 'Открепить сообщение'],
    ['Search messages', 'Поиск сообщений'],
    ['All my boards', 'Все мои комнаты'],
    ['Channel settings', 'Настройки канала'],
    ['Enable channel mode', 'Включить режим канала'],
    ['Reconnect agent', 'Переподключить агента'],
    ['session status unknown', 'статус сессии неизвестен'],
    [' replied in #', ' ответ №'],
  ]) {
    assert.ok(en.includes(source), source);
    assert.ok(ru.includes(translated), translated);
    assert.ok(!ru.includes(source), source);
  }
});
