#!/usr/bin/env python3
"""Slices 2/3/7: owned real services, binaries and byte inventories."""
from cluster import *
import concurrent.futures,hashlib,datetime
E=S/'evidence/237'
TOOL=ROOT/'bin/sol-storetool'
def store(c,op,key,data=None,check=True):
 p=subprocess.run([str(TOOL),op,key],cwd=ROOT,env=c.env,input=data,capture_output=True,timeout=100)
 if check:assert p.returncode==0,(op,key,p.stderr.decode())
 return p

def restart(c,point=None):
 c.stop('flamed');env=dict(c.env)
 if point:env['FLAME_CRASH_AT']=point
 c.spawn('flamed',[str(ROOT/'bin/flamed'),'serve'],env)
 wait(c.health,20,'flamed ready')

def call_once(c,j,body):
 try:return c.api('/v1/jobs/'+j,'PUT',body)
 except (OSError,http.client.HTTPException) as ex:return ('lost',str(type(ex).__name__))

def crashed(c,name):
 p=c.procs[name];rc=p.wait(timeout=90);assert rc==86,(name,rc,(c.w/(name+'.log')).read_text()[-2000:]);print('crash',name,'exit',rc,flush=True)

def audit(c,terminal=True):
 p=c.cli('debug','audit','--require-terminal='+str(terminal).lower(),'--blobs',check=False)
 print(p.stdout.decode(),p.stderr.decode(),flush=True);assert p.returncode==0,'bucket audit failed'
 return p.stdout.decode()

def repair():
 records=[]
 with Proxy() as proxy:
  with Cluster('repair237',extra={'FLAME_S3_ENDPOINT':proxy.url,'FLAME_LEASE':'3s','FLAME_SESSION_TTL':'6s','FLAME_ADMIT_TIMEOUT':'2s'}) as c:
   # Both accepted and claimed on one real session; fast job crashes the agent before outcome.
   a,st,_=c.submit('sleep 1; echo fast > out/x',max_attempts=3);assert st==200
   b,st,_=c.submit('sleep 12; echo sibling > out/x',max_attempts=3);assert st==200
   c.agent('a',flags=['--vcpus','2'],envextra={'FLAME_CRASH_AT':'agent.before_outcome'})
   crashed(c,'a')
   stage=c.sql("select job_id,attempt_id,state,command_started,settled from attempts order by job_id")
   keys=c.cli('debug','bucket-ls','jobs/').stdout.decode();assert '/output.tar' in keys and '/outcome.json' not in keys,(stage,keys)
   proxy.block_get=True
   time.sleep(10) # multiple real reaper ticks, longer than both TTL and lease
   outage=c.sql("select job_id,state,charged,dispatched from jobs order by job_id")
   assert c.sql("select count(*) from jobs where state='FAILED'")=='0',outage
   charges=c.sql('select sum(charged) from jobs');time.sleep(3);assert c.sql('select sum(charged) from jobs')==charges,'repeated loss processing double charged'
   proxy.block_get=False;c.agent('b',flags=['--vcpus','2'])
   for j,want in [(a,b'fast\n'),(b,b'sibling\n')]:assert(c.success(j,90)/'x').read_bytes()==want
   records.append({'stage_at_agent_crash':stage,'keys_at_crash':keys,'during_outage':outage,'charges_stable':charges})
   c.stop('b')
   # One-shot HTTP submits: the client never retries or completes these jobs.
   for point in ['submit.after_intent','submit.after_spec']:
    restart(c,point);j=uuid.uuid4().hex
    response=call_once(c,j,{'image':'sol:x86','command':['sh','-c','echo recovered > out/x'],'max_attempts':3})
    crashed(c,'flamed')
    if point=='submit.after_intent':
     restart(c);wait(lambda:c.sql(f"select count(*) from jobs where job_id='{j}'")=='0',12,'never accepted intent removed');records.append({'point':point,'job':j,'response':response,'accepted':False});continue
    # Same durable job is repaired, then interrupted during finalization twice.
    restart(c,'decide.after_intent');c.agent('final')
    crashed(c,'flamed');mid=c.sql(f"select state from jobs where job_id='{j}'");assert mid=='FINALIZING',mid
    # Publishing recovery itself crosses decide.after_result only in Decide, so use a
    # second job for after_result if startup's publish does not hit that crash point.
    restart(c);assert(c.success(j,90)/'x').read_bytes()==b'recovered\n'
    records.append({'point':point,'job':j,'response':response,'mid':mid,'final':c.job(j)})
   restart(c,'decide.after_result');j,st,_=c.submit('echo result-crash > out/x');assert st==200
   crashed(c,'flamed');restart(c);assert(c.success(j,90)/'x').read_bytes()==b'result-crash\n'
   records.append({'point':'decide.after_result','job':j,'final':c.job(j)})
   assert c.sql("select count(*) from jobs where state in ('ADMITTING','FINALIZING') or charged>max_attempts")=='0'
   audit(c);print('s3-repair checked autonomous recovery and stable charges',flush=True)
 (E/'s3-repair.json').write_text(json.dumps(records,indent=2))

def signed_bytes(s,data):
 r=urllib.request.Request(s['url'],data=data,method=s['method'],headers=s.get('headers',{}))
 with urllib.request.urlopen(r,timeout=20) as resp:return resp.status

def gc():
 with Cluster('gc237',extra={'FLAME_SIGNED_TTL':'6s'}) as c:
  reused=b'old blob later referenced';d='sha256:'+hashlib.sha256(reused).hexdigest();key='blobs/sha256/'+d[7:9]+'/'+d[7:]
  # Actual key spelling comes from domain format (documented blobs/sha256/HEX).
  store(c,'put',key,reused)
  j=uuid.uuid4().hex;body={'image':'sol:x86','command':['true'],'inputs':[{'name':'reuse','digest':d,'size':len(reused)}]}
  with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
   a=pool.submit(c.api,'/v1/jobs/'+j,'PUT',body);b=pool.submit(c.cmd,[str(ROOT/'bin/flamed'),'gc','--delete'],None,False)
   submit=a.result();refused=b.result()
  assert submit[0]==200,submit;assert refused.returncode!=0,refused.stdout;assert store(c,'get',key).stdout==reused
  c.agent('a');c.success(j);c.stop('a')
  disposable={'blobs/sha256/'+hashlib.sha256(b'orphan').hexdigest()[:2]+'/'+hashlib.sha256(b'orphan').hexdigest():b'orphan'}
  for k,v in disposable.items():store(c,'put',k,v)
  # Previously issued upload remains authorized while offline maintenance holds exclusivity.
  pending,st,_=c.submit('true');assert st==200
  n,s=uuid.uuid4().hex,uuid.uuid4().hex;cap={'vcpus':1,'mem_mib':512,'disk_mib':8192}
  st,_,b=c.api(f'/v1/nodes/{n}/sessions/{s}','PUT',{'name':'signed-upload','arch':'amd64','capabilities':['firecracker'],'capacity':cap},agent=True);assert st==200,(st,b)
  st,_,b=c.api(f'/v1/sessions/{s}/claims/{uuid.uuid4().hex}','PUT',{'free':cap},agent=True);assert st==200,(st,b);aid=json.loads(b)['grants'][0]['attempt_id']
  st,_,b=c.api(f'/v1/attempts/{aid}/uploads','POST',{'session_id':s,'names':['output.tar']},agent=True);assert st==200,(st,b);upload=json.loads(b)['uploads']['output.tar'];issued=time.monotonic()
  c.stop('flamed')
  inventory={x['Key']:store(c,'get',x['Key']).stdout for x in json.loads(store(c,'list','').stdout)}
  dry=c.cmd([str(ROOT/'bin/flamed'),'gc']).stdout.decode();expected=set(disposable);actual={l.strip()[13:] for l in dry.splitlines() if l.strip().startswith('would delete ')};assert actual==expected,(dry,expected)
  p=c.spawn('gc',[str(ROOT/'bin/flamed'),'gc','--delete']);wait(lambda:'maintenance lock held' in (c.w/'gc.log').read_text(),5,'exclusive lock ownership');locked=time.monotonic()
  blocked=c.cmd([str(ROOT/'bin/flamed'),'serve'],check=False);assert blocked.returncode!=0,'serve started under exclusive maintenance'
  assert p.poll() is None and signed_bytes(upload,b'authorized partial upload')==200
  first_absent=None
  while p.poll() is None:
   if store(c,'get',next(iter(disposable)),check=False).returncode!=0:first_absent=time.monotonic();break
   time.sleep(.1)
  assert p.wait(timeout=30)==0,(c.w/'gc.log').read_text();ended=time.monotonic()
  if first_absent is None:first_absent=ended
  assert first_absent-locked>=5.9,(first_absent,locked)
  after={x['Key'] for x in json.loads(store(c,'list','').stdout)};assert set(inventory)-after==expected
  for k,v in inventory.items():
   if k not in expected:assert store(c,'get',k).stdout==v,('protected bytes changed',k)
  assert store(c,'get',f'jobs/{pending}/attempts/{aid}/output.tar').stdout==b'authorized partial upload'
  dry2=c.cmd([str(ROOT/'bin/flamed'),'gc']).stdout.decode();assert 'would delete' not in dry2,dry2
  restart(c);audit(c,False)
  record={'reused_key':key,'online_gc_exit':refused.returncode,'dry_run':dry,'expected_deleted':sorted(expected),'actual_deleted':sorted(set(inventory)-after),'issued_monotonic':issued,'lock_monotonic':locked,'earliest_observed_deletion':first_absent,'gc_log':(c.w/'gc.log').read_text(),'second_dry_run':dry2,'protected_inventory_count':len(inventory)-len(expected)}
  (E/'s7-gc.json').write_text(json.dumps(record,indent=2));print('s7-gc PASS lock orders; upload drained; exact deletion set; all protected bytes unchanged',flush=True)

if __name__=='__main__':
 lock=open('/run/lock/flamethrower-gate.lock','w');fcntl.flock(lock,fcntl.LOCK_EX)
 {'s3-repair':repair,'s7-gc':gc}[sys.argv[1]]()
