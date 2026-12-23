#!/usr/bin/env python3
"""Fixed output/classification fixtures and exact-PID launcher death, both launchers."""
import os,sys,json,subprocess,tempfile,pathlib,fcntl,time,signal,shutil
import host_runs
root=pathlib.Path.cwd(); evidence=root/'agent_work/adversarial/sol/evidence'
lock=open('/run/lock/flamethrower-gate.lock','w');fcntl.flock(lock,fcntl.LOCK_EX)
w=pathlib.Path(tempfile.mkdtemp(prefix='flamethrower-sol-local-'));env=dict(os.environ,TMPDIR=str(w))
def run(args):
 p=subprocess.run([str(root/'bin/flame'),*args],cwd=root,env=env,capture_output=True,text=True,timeout=60)
 return p
for launcher in ['sdk','config-file']:
 for name,command,state,reason,exit,contents in [
 ('success','printf fixture > /work/out/x','SUCCEEDED','ok',0,{'x':b'fixture'}),
 ('empty','true','SUCCEEDED','ok',0,{}),
 ('nonzero','printf partial > /work/out/x; exit 17','FAILED','exit_nonzero',17,{'x':b'partial'})]:
  expected=w/('expect-'+launcher+name);expected.mkdir()
  for n,b in contents.items():(expected/n).write_bytes(b)
  digest=run(['debug','pack-sha',str(expected)]).stdout.split()[0]
  out=w/('out-'+launcher+name)
  p=run(['run-local','--json','--launcher',launcher,'--out',str(out),'--','/bin/sh','-c',command]);data=json.loads(p.stdout);assert p.returncode==0,(p.returncode,p.stderr)
  (evidence/f'local-{launcher}-{name}.json').write_text(p.stdout)
  assert (data['state'],data['reason'],data['exit_code'],data['output_sha256'])==(state,reason,exit,digest),data
  assert {f.name:f.read_bytes() for f in out.iterdir()}==contents
  print(launcher,name,'classification, exit, independent digest, extracted files PASS',flush=True)
 # Save launcher PID before doing anything to it. Actual child identities come from its owned cgroup.
 p=subprocess.Popen([str(root/'bin/flame'),'run-local','--json','--launcher',launcher,'--','/bin/sleep','600'],cwd=root,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE)
 (w/f'{launcher}.pid').write_text(str(p.pid))
 cg=pathlib.Path(f'/sys/fs/cgroup/flamethrower/run-local-{p.pid}')
 owned=[];deadline=time.monotonic()+20
 while time.monotonic()<deadline:
  for f in cg.glob('attempt-*/cgroup.procs'):
   for n in f.read_text().split():
    pid=int(n)
    try:
     if pathlib.Path(f'/proc/{pid}/comm').read_text().strip()=='firecracker':owned.append((pid,f.parent))
    except FileNotFoundError:pass
  if owned:break
  if p.poll() is not None:raise AssertionError(p.communicate())
  time.sleep(.03)
 assert owned,'missed VMM barrier'
 assert pathlib.Path(f'/proc/{p.pid}/cwd').resolve()==root
 for pid,attemptcg in owned:
  cwd=pathlib.Path(f'/proc/{pid}/cwd').resolve();assert cwd==root or str(cwd).startswith(str(w)),cwd
  assert pathlib.Path(f'/proc/{pid}/exe').resolve().name=='firecracker'
  drive=list(w.glob('flamethrower-run-local-*/attempt/output.drive'))
  assert drive and drive[-1].read_bytes()[:4096]==b'\0'*4096,'missed pre-record barrier'
 owned_slots=set()
 for pid,_ in owned:
  for fd in pathlib.Path(f'/proc/{pid}/fd').iterdir():
   try:target=os.readlink(fd)
   except FileNotFoundError:continue
   if target.startswith('/run/lock/flamethrower-vm-slots/slot-'):owned_slots.add(target)
 assert len(owned_slots)==1,('no unique VMM-owned slot',owned_slots)
 print(launcher,'owned slot',list(owned_slots),flush=True)
 print(launcher,'signal exact launcher',p.pid,'children',[(n,str(c)) for n,c in owned],flush=True)
 unrelated=host_runs.snapshot();os.kill(int((w/f'{launcher}.pid').read_text()),signal.SIGKILL);p.communicate(timeout=5);host_runs.verify(unrelated)
 deadline=time.monotonic()+5
 while time.monotonic()<deadline and any((c/'cgroup.procs').read_text().strip() for _,c in owned):time.sleep(.05)
 assert all(not(c/'cgroup.procs').read_text().strip() for _,c in owned),'cgroup not empty'
 for pid,_ in owned:
  while time.monotonic()<deadline and pathlib.Path(f'/proc/{pid}').exists():time.sleep(.03)
  assert not pathlib.Path(f'/proc/{pid}').exists(),'VMM survived the bounded departure window'
 # The only VMM was ours while gate is held; check slot that was formerly held is available.
 reclaimed=[]
 for path in owned_slots:
  f=open(path,'r+');fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB);reclaimed.append(f)
 assert len(reclaimed)==len(owned_slots),'victim slot was not reacquired'
 for f in reclaimed:f.close()
 slots=[]
 for n in range(4):
  f=open(f'/run/lock/flamethrower-vm-slots/slot-{n}','r+')
  try:fcntl.flock(f,fcntl.LOCK_EX|fcntl.LOCK_NB);slots.append(f)
  except BlockingIOError:f.close()
 assert slots,'no slot reacquired'
 print(launcher,'VMM gone, cgroup empty, slots available',len(slots),flush=True)
 for f in slots:f.close()
 for c in cg.glob('attempt-*'):c.rmdir()
 cg.rmdir()
shutil.rmtree(w)
