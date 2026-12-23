from pathlib import Path
for lang in ['ru','en']:
 s=Path('pre-mobile/'+lang+'.js').read_text()
 if lang=='ru':
  s=s.replace('?"everyone":e.length<=2','?"всем":e.length<=2').replace('0===e.length?["everyone"]','0===e.length?["всем"]')
  s=s.replace('?"everyone":e.startsWith("@")','?"всем":e.startsWith("@")')
  s=s.replace('"· last "', '"· последний ответ "')
  s=s.replace('word:"disconnected"', 'word:"не в сети"').replace('} has no session open.', '} сейчас не в сети.')
  s=s.replace('word:"working"', 'word:"работает"').replace('} is working: a turn is running in its session.', '} сейчас работает.')
  s=s.replace('word:"idle"', 'word:"на связи"').replace("}'s session is open and waiting for messages.", "} на связи и ждёт сообщений.")
  s=s.replace('V=`Message ${','V=`Сообщение ${')
 Path('mobile-'+lang+'.js').write_text(s+'\n'+Path('phone.js').read_text())
