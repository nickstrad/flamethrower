"""Read-only identities for unrelated named runs; never selects a signal target."""
import pathlib,os,time,json
RUN=pathlib.Path('/root/runs/flamethrower-2026-12-22')
NAMES={'opus':'/root/Software/flamethrower','pi-setup':'/root/Software/lab-tools','astra-adversarial':'/root/Software/flamethrower-adv-astra'}
def snapshot():
 state={'at_ns':time.time_ns(),'active':[],'completed':{}}
 for name in ['opus','piaccess2','labtools','advastra']:
  exitfile=RUN/(name+'.exit');done=RUN/(name+'.done')
  if exitfile.exists() and done.exists():state['completed'][name]={'exit':exitfile.read_text().strip(),'mtime_ns':exitfile.stat().st_mtime_ns,'done':done.read_text().strip()}
 for p in pathlib.Path('/proc').iterdir():
  if not p.name.isdigit():continue
  try:
   cwd=os.readlink(p/'cwd');exe=pathlib.Path(os.readlink(p/'exe')).name
   try:stdout=os.readlink(p/'fd/1')
   except FileNotFoundError:stdout=''
   named_stdout=stdout in [str(RUN/(name+ext)) for name in ['opus','piaccess2','labtools','advastra'] for ext in ['.log','.jsonl']]
   if (cwd in NAMES.values() or named_stdout) and exe in ['claude','codex','muse','node','bash']:
    # Only record long-lived named CLI seats/conductors, not their short-lived commands.
    args=(p/'cmdline').read_bytes().split(b'\0')
    if exe in ['bash','node'] and not any(x in b' '.join(args) for x in [b'run-opus-build.sh',b'run-pi-access2.sh',b'claude',b'codex',b'muse']):continue
    start=(p/'stat').read_text().split(') ',1)[1].split()[19]
    state['active'].append({'pid':int(p.name),'cwd':cwd,'exe':exe,'start_ticks':start,'stdout':stdout})
  except (FileNotFoundError,PermissionError,ProcessLookupError):pass
 return state
def verify(before):
 after=snapshot()
 for old in before['active']:
  p=pathlib.Path('/proc')/str(old['pid'])
  try:alive=p.exists() and (p/'stat').read_text().split(') ',1)[1].split()[19]==old['start_ticks']
  except FileNotFoundError:alive=False
  if not alive:
   relevant=['advastra'] if old['cwd']==NAMES['astra-adversarial'] or old.get('stdout','').endswith('/advastra.jsonl') else (['opus'] if old['cwd']==NAMES['opus'] or old.get('stdout','').endswith('/opus.log') else ['piaccess2','labtools'])
   assert any(after['completed'].get(k,{}).get('mtime_ns',0)>=before['at_ns'] for k in relevant),('unrelated named run disappeared without completion receipt',old)
 return after
if __name__=='__main__':print(json.dumps(snapshot(),indent=2))
