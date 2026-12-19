from pathlib import Path
for lang in ['ru','en']:
 s=Path('pre-mobile/'+lang+'.js').read_text()
 if lang=='ru':
  s=s.replace('?"everyone":e.length<=2','?"всем":e.length<=2').replace('0===e.length?["everyone"]','0===e.length?["всем"]')
  s=s.replace('V=`Message ${','V=`Сообщение ${')
 Path('mobile-'+lang+'.js').write_text(s+'\n'+Path('phone.js').read_text())
