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
   stage=c.sql("select job_id,attempt_id,session_id,state,command_started,settled from attempts order by job_id")
   assert c.sql('select count(*) from attempts')=='2' and c.sql('select count(distinct session_id) from attempts')=='1',stage
   keys=c.cli('debug','bucket-ls','jobs/').stdout.decode();assert '/output.tar' in keys and '/outcome.json' not in keys,(stage,keys)
   proxy.block_get=True
   time.sleep(10) # multiple real reaper ticks, longer than both TTL and lease
   outage=c.sql("select job_id,state,charged,dispatched from jobs order by job_id")
   assert c.sql("select count(*) from jobs where state='FAILED'")=='0',outage
   assert c.sql("select count(*) from attempts where state='LOST' and not settled")=='2','outage did not reach two unsettled LOST grants'
   blocked=[x for x in proxy.events if x.get('blocked') and x['path'].endswith('/outcome.json')];assert blocked,'reaper did not reach blocked outcome read'
   charges=c.sql('select sum(charged) from jobs');time.sleep(3);assert c.sql('select sum(charged) from jobs')==charges,'repeated loss processing double charged'
   proxy.block_get=False;c.agent('b',flags=['--vcpus','2'])
   for j,want in [(a,b'fast\n'),(b,b'sibling\n')]:assert(c.success(j,90)/'x').read_bytes()==want
   exact_counts=c.sql('select job_id,charged,dispatched from jobs order by job_id')
   assert c.sql('select count(*) from jobs where charged=1 and dispatched=2')=='2',exact_counts
   time.sleep(3)
   assert c.sql('select job_id,charged,dispatched from jobs order by job_id')==exact_counts,'repeated loss processing charged again after recovery'
   records.append({'reaper_blocked_outcome_reads':blocked,'exact_counts_after_recovery':exact_counts,'stage_at_agent_crash':stage,'keys_at_crash':keys,'during_outage':outage,'charges_stable':charges})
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
    # Startup repair republishes this SAME job, then crashes after result durability.
    env=dict(c.env,FLAME_CRASH_AT='decide.after_result')
    c.spawn('flamed',[str(ROOT/'bin/flamed'),'serve'],env)
    crashed(c,'flamed')
    mid2=c.sql(f"select state from jobs where job_id='{j}'");assert mid2=='FINALIZING',mid2
    persisted=store(c,'get',f'jobs/{j}/result.json').stdout
    restart(c);assert(c.success(j,90)/'x').read_bytes()==b'recovered\n'
    assert store(c,'get',f'jobs/{j}/result.json').stdout==persisted,'same-job result changed after second finalization crash'
    records.append({'point':point,'job':j,'response':response,'after_intent':mid,'after_result':mid2,'immutable_result':json.loads(persisted),'final':c.job(j)})
   assert c.sql("select count(*) from jobs where state in ('ADMITTING','FINALIZING') or charged>max_attempts")=='0'
   audit(c);print('s3-repair checked autonomous recovery and stable charges',flush=True)
 (E/'s3-repair.json').write_text(json.dumps(records,indent=2))

def signed_bytes(s,data):
 r=urllib.request.Request(s['url'],data=data,method=s['method'],headers=s.get('headers',{}))
 with urllib.request.urlopen(r,timeout=20) as resp:return resp.status

def gc():
 with Proxy() as object_proxy:
  with Cluster('gc237',extra={'FLAME_SIGNED_TTL':'6s','FLAME_S3_ENDPOINT':object_proxy.url}) as c:
   reused=b'old blob later referenced';d='sha256:'+hashlib.sha256(reused).hexdigest();key='blobs/sha256/'+d[7:9]+'/'+d[7:]
   # Typed key format: blobs/sha256/<first-two-hex>/<digest-hex>.
   store(c,'put',key,reused)
   j=uuid.uuid4().hex;body={'image':'sol:x86','command':['true'],'inputs':[{'name':'reuse','digest':d,'size':len(reused)}]}
   with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
    a=pool.submit(c.api,'/v1/jobs/'+j,'PUT',body);b=pool.submit(c.cmd,[str(ROOT/'bin/flamed'),'gc','--delete'],None,False)
    submit=a.result();refused=b.result()
   assert submit[0]==200,submit;assert refused.returncode!=0 and b'maintenance lock' in refused.stderr.lower(),(refused.stdout,refused.stderr);assert store(c,'get',key).stdout==reused
   c.agent('a');c.success(j);c.stop('a')
   disposable={'blobs/sha256/'+hashlib.sha256(b'orphan').hexdigest()[:2]+'/'+hashlib.sha256(b'orphan').hexdigest():b'orphan'}
   # A losing file under a terminal job and an old-epoch file without a current grant.
   disposable[f'jobs/{j}/attempts/{uuid.uuid4().hex}/output.tar']=b'losing partial output'
   disposable[f'jobs/{uuid.uuid4().hex}/attempts/{uuid.uuid4().hex}/output.tar']=b'old epoch partial output'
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
   blocked=c.cmd([str(ROOT/'bin/flamed'),'serve'],check=False);assert blocked.returncode!=0 and b'maintenance lock' in blocked.stderr.lower(),(blocked.stdout,blocked.stderr)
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
   import urllib.parse
   query=urllib.parse.parse_qs(urllib.parse.urlparse(upload['url']).query)
   expiry=datetime.datetime.strptime(query['X-Amz-Date'][0],'%Y%m%dT%H%M%SZ').replace(tzinfo=datetime.timezone.utc).timestamp()+int(query['X-Amz-Expires'][0])
   deletes=[x for x in object_proxy.events if x['method']=='DELETE' and x['status'] in [200,204]]
   assert len(deletes)==len(expected),deletes
   first_delete=deletes[0]['persisted_walltime'];assert first_delete>=expiry,(first_delete,expiry)
   record={'signed_upload_expiry_unix':expiry,'first_delete_unix':first_delete,'delete_events':deletes,'reused_key':key,'online_gc_exit':refused.returncode,'dry_run':dry,'expected_deleted':sorted(expected),'actual_deleted':sorted(set(inventory)-after),'issued_monotonic':issued,'lock_monotonic':locked,'earliest_observed_deletion':first_absent,'gc_log':(c.w/'gc.log').read_text(),'second_dry_run':dry2,'protected_inventory_count':len(inventory)-len(expected)}
   (E/'s7-gc.json').write_text(json.dumps(record,indent=2));print('s7-gc PASS lock orders; upload drained; exact deletion set; all protected bytes unchanged',flush=True)

def submit_case():
 # Hold the first real spec PUT after durability, so resends meet ADMITTING.
 with Proxy() as object_proxy:
  with Cluster('submit237',extra={'FLAME_S3_ENDPOINT':object_proxy.url}) as c:
   j=uuid.uuid4().hex;command='echo original-pin > out/x';body={'image':'sol:x86','command':['sh','-c',command]}
   key=f'jobs/{j}/spec.json';phases=[]
   tag=json.loads(c.cli('image','get','sol:x86').stdout);original=tag['manifest']
   with Proxy(int(c.env['FLAME_LISTEN'].split(':')[1])) as cp:
    c.url=cp.url;object_proxy.hold_log=key
    with concurrent.futures.ThreadPoolExecutor(max_workers=3) as pool:
     invoked=time.monotonic();barrier_deadline=invoked+12
     phases.append({'phase':'first_submit_invoked','at':invoked})
     first=pool.submit(call_once,c,j,body)
     try:
      assert object_proxy.arrived.wait(10),'first spec PUT did not reach durable barrier'
      stage=c.sql(f"select state from jobs where job_id='{j}'");assert stage=='ADMITTING',stage
      spec=json.loads(store(c,'get',key).stdout)
      assert spec['image']==original,(spec['image'],original)
      phases.append({'phase':'spec_durable_before_confirmation','at':time.monotonic(),'row':stage})
      archs=json.loads(json.dumps(original['archs']));archs['amd64']['boot_args']+=' sol-moved=1'
      st,_,b=c.api('/v1/images/sol/tags/x86','PUT',{'init_contract':1,'archs':archs,'expect':tag['digest']});assert st==200,(st,b)
      phases.append({'phase':'tag_moved_while_first_reply_held','at':time.monotonic()})
      equiv={**body,'env':{},'inputs':[],'resources':{'vcpus':1,'mem_mib':256,'scratch_mib':128,'output_mib':64,'log_mib':16},'timeout_s':300,'max_attempts':3,'arch':'any'}
      different={**body,'command':['true']}
      f=pool.submit(c.api,'/v1/jobs/'+j,'PUT',equiv);g=pool.submit(c.api,'/v1/jobs/'+j,'PUT',different)
      eq=f.result(timeout=max(.01,barrier_deadline-time.monotonic()))
      conf=g.result(timeout=max(.01,barrier_deadline-time.monotonic()))
      assert eq[0]==200 and conf[0]==409,(eq,conf)
      response=json.loads(eq[2]);assert response['spec']==spec,(response,spec)
      assert c.sql('select count(*) from jobs')=='1' and c.sql('select count(*) from attempts')=='0'
      keys=json.loads(store(c,'list','jobs/').stdout);assert len(keys)==1,keys
      phases.append({'phase':'concurrent_resends_recovered_original_or_conflicted','at':time.monotonic(),'equivalent_status':eq[0],'conflict_status':conf[0]})
      # No resend is still in flight; only the original API response is dropped.
      assert time.monotonic()<barrier_deadline,'ADMITTING barrier work exceeded 12 s budget'
      cp.drop_path='/v1/jobs/'+j
     finally:
      object_proxy.release.set()
     lost=first.result(timeout=15);assert lost[0]=='lost' and cp.drop_done,lost
    phases.append({'phase':'original_submit_reply_lost','at':time.monotonic()})
    assert json.loads(store(c,'get',key).stdout)==spec,'original durable spec changed'
    c.agent('a');assert(c.success(j,90)/'x').read_bytes()==b'original-pin\n';job=c.job(j)
    assert job['dispatched']==1 and job['executions']==1 and len(job['attempts'])==1,job
    phases.append({'phase':'same_job_real_agent_completed_once','at':time.monotonic(),'attempt_id':job['attempts'][0]['attempt_id']})
    audit(c)
    (E/'s2-submit.json').write_text(json.dumps({'phase_history':phases,'held_row_state':stage,'lost_reply':lost,'equivalent_status':eq[0],'conflict_status':conf[0],'original_spec':spec,'final_job':job},indent=2))
    print('s2-submit PASS ADMITTING after durable spec; tag moved; explicit-default replay/conflict; original reply lost; same job one real grant/execution and matching output',flush=True)

def backlog():
 # Measure fixture startup before starting the backlog. Every possible dispatch
 # gets its full stage/run/collect budgets plus lease/reaper/claim time.
 began=time.monotonic()
 with Cluster('backlog237') as c:
  setup_overhead=time.monotonic()-began
  bound=4*4*(120+5+120+10+2+1)+2*setup_overhead+1
  print('backlog bound: N=4 max_dispatches=4 stage=120 timeout=5 collect=120 lease=10 reaper=1 claim=2; measured startup=',setup_overhead,'overhead budget=',2*setup_overhead+1,'B=',bound,flush=True)
  cap={'vcpus':2,'mem_mib':1024,'disk_mib':8192};one={**cap,'vcpus':1};n,s=uuid.uuid4().hex,uuid.uuid4().hex
  st,_,b=c.api(f'/v1/nodes/{n}/sessions/{s}','PUT',{'name':'backlog-barrier','arch':'amd64','capabilities':['firecracker'],'capacity':cap},agent=True);assert st==200,(st,b)
  occupied,st,_=c.submit('echo occupied > out/x',timeout_s=5,max_attempts=1);assert st==200
  history=[]
  def claim(cid,free):
   event={'claim_id':cid,'free':free,'invoke':time.monotonic()};history.append(event)
   try:st,_,b=c.api(f'/v1/sessions/{s}/claims/{cid}','PUT',{'free':free},agent=True)
   except (OSError,http.client.HTTPException):event.update(response=time.monotonic(),reply='lost');raise
   assert st==200,(st,b);grants=json.loads(b)['grants']
   event.update(response=time.monotonic(),reply='definite',attempts=[x['attempt_id'] for x in grants],jobs=[x['spec']['job_id'] for x in grants])
   return grants
  cid=uuid.uuid4().hex
  with Proxy(int(c.env['FLAME_LISTEN'].split(':')[1])) as cp:
   cp.drop_path=f'/v1/sessions/{s}/claims/{cid}';url=c.url;c.url=cp.url
   try:claim(cid,one);raise AssertionError('claim reply not lost')
   except (OSError,http.client.HTTPException):pass
   assert cp.drop_done
   durable=c.sql(f"select attempt_id from attempts where job_id='{occupied}'")
   assert durable and c.sql('select count(*) from attempts')=='1','lost first claim did not persist exactly one grant'
   persistence={'attempt_id':durable,'observed_at':time.monotonic(),'proxy_events':[x for x in cp.events if x['path']==cp.drop_path]}
   older,st,_=c.submit('echo older > out/x',resources={'vcpus':2},timeout_s=5,max_attempts=1);assert st==200
   small=[]
   for i in range(2):j,st,_=c.submit(f'echo small-{i} > out/x',timeout_s=5,max_attempts=1);assert st==200;small.append(j)
   tag=json.loads(c.cli('image','get','sol:x86').stdout)['manifest'];st,_,b=c.api('/v1/images/sol/tags/multi','PUT',{'init_contract':1,'archs':{'amd64':tag['archs']['amd64'],'arm64':tag['archs']['amd64']}});assert st==200,(st,b)
   ineligible,st,_=c.submit('true',image='sol:multi',arch='arm64');assert st==200
   # Replaying the original lost claim cannot mint another grant when free changes.
   replay=claim(cid,cap);assert len(replay)==1 and replay[0]['attempt_id']==durable and replay[0]['spec']['job_id']==occupied,'replay changed the durable occupied grant'
   replay2=claim(cid,{'vcpus':0,'mem_mib':0,'disk_mib':0});assert [x['attempt_id'] for x in replay2]==[durable] and [x['spec'] for x in replay2]==[x['spec'] for x in replay],'replay changed grant identity/spec'
   assert c.sql('select count(*) from attempts')=='1'
   totals=c.sql("select sum(vcpus),sum(mem_mib),sum(disk_mib) from attempts where state in ('LEASED','RUNNING')");assert totals=='1|256|208',totals
   # D23 blocks both younger jobs behind the two-slot eligible job. The node's
   # advertised free is a ceiling: saying two free cannot erase the occupied slot.
   assert claim(uuid.uuid4().hex,cap)==[],'younger job bypassed the blocked older job (D23)'
   assert c.sql('select count(*) from attempts')=='1'
   st,_,b=c.api('/v1/attempts/'+durable+'/release','POST',{'session_id':s},agent=True);assert st==200,(st,b)
   # The released oldest job is pending again and must precede the older two-slot
   # job, which still blocks the younger jobs after this one-slot grant.
   full=claim(uuid.uuid4().hex,cap);assert len(full)==1 and full[0]['spec']['job_id']==occupied,'full-capacity claim did not start with oldest pending job'
   assert c.sql('select count(*) from attempts')=='2'
   for a in full:
    st,_,b=c.api('/v1/attempts/'+a['attempt_id']+'/release','POST',{'session_id':s},agent=True);assert st==200,(st,b)
   assert c.sql("select count(*) from attempts where state in ('LEASED','RUNNING')")=='0'
   assert c.sql(f"select charged||'|'||dispatched from jobs where job_id='{occupied}'")=='0|2'
   c.url=url
  # No manual completions: one real two-slot agent drains the four runnable jobs.
  c.agent('real',flags=['--vcpus','2','--mem-mib','1024'])
  for j,want in [(occupied,b'occupied\n'),(older,b'older\n'),(small[0],b'small-0\n'),(small[1],b'small-1\n')]:assert (c.success(j,90)/'x').read_bytes()==want
  for j in small:
   assert c.sql(f"select min(granted_at) <= (select min(granted_at) from attempts where job_id='{j}') from attempts where job_id='{older}'")=='t','younger small job granted before older two-slot job'
  assert c.job(ineligible)['state']=='PENDING' and c.job(ineligible)['wait_reason']=='no_eligible_node',c.job(ineligible)
  assert c.sql("select count(*) from jobs where state not in ('SUCCEEDED','FAILED','CANCELLED')")=='1'
  elapsed=time.monotonic()-began;assert elapsed<bound
  (E/'s3-backlog.json').write_text(json.dumps({'bound_s':bound,'measured_setup_overhead_s':setup_overhead,'elapsed_s':elapsed,'claim_history':history,'first_grant_persistence':persistence,'replayed_grant':[{'attempt_id':x['attempt_id'],'spec':x['spec']} for x in replay],'live_reservations':totals,'jobs':[c.job(j) for j in [occupied,older,*small,ineligible]]},indent=2))
  st,_,b=c.api('/v1/jobs/'+ineligible+'/cancel','POST',{});assert st==200,(st,b)
  audit(c);print('s3-backlog PASS lost original grant replayed across capacity changes; D23 head-of-line blocking; real backlog drained within computed bound',flush=True)

def damage():
 reports=[]
 with Cluster('damage-source237') as c:
  j,st,_=c.submit('echo undamaged > out/x');assert st==200;c.agent('a');c.success(j);c.stop('a');audit(c)
  job=c.job(j);winner=job['winner'];c.stop('flamed')
  inv={x['Key']:store(c,'get',x['Key']).stdout for x in json.loads(store(c,'list','').stdout)}
  for kind,key in [('output',f'jobs/{j}/attempts/{winner}/output.tar'),('outcome',f'jobs/{j}/attempts/{winner}/outcome.json'),('spec',f'jobs/{j}/spec.json'),('result',f'jobs/{j}/result.json')]:
   # Each corruption exists only in a fresh disposable bucket prefix and SQL schema.
   d=Cluster('damage-'+kind);d.cmd([str(ROOT/'bin/flamed'),'migrate'])
   try:
    for k,v in inv.items():store(d,'put',k,v)
    good=inv[key];bad=good[:max(1,len(good)//2)];store(d,'put',key,bad)
    rebuild=d.cmd([str(ROOT/'bin/flamed'),'rebuild'],check=False);aud=d.cli('debug','audit','--require-terminal=false','--blobs',check=False)
    row=d.sql(f"select state,coalesce(winner,'-') from jobs where job_id='{j}'")
    print(kind,'damaged key',key,'rebuild exit',rebuild.returncode,'row',row,'audit exit',aud.returncode,flush=True)
    print(rebuild.stdout.decode(),aud.stdout.decode(),aud.stderr.decode(),flush=True)
    # Audit must never call corrupted winner bytes healthy. Rebuild may project durable
    # metadata despite byte damage; that administrative policy is not specified.
    assert aud.returncode!=0,('healthy damaged object',key,aud.stdout)
    if kind=='spec':assert row=='',('damaged spec projected a validated row',row)
    if kind=='result':assert row=='PENDING|-',('damaged result projected terminal truth',row)
    if kind in ['spec','result']:assert b'unreadable' in rebuild.stdout and (key.encode() in rebuild.stdout),rebuild.stdout
    reports.append({'kind':kind,'offending_key':key,'rebuild_exit':rebuild.returncode,'rebuild':rebuild.stdout.decode(),'audit_exit':aud.returncode,'audit':aud.stdout.decode(),'audit_stderr':aud.stderr.decode(),'row':row})
    store(d,'put',key,good)
    # Recreate schema so the restore control cannot inherit a damaged projection.
    d.sql(f'drop schema {d.id} cascade');d.cmd([str(ROOT/'bin/flamed'),'migrate']);d.cmd([str(ROOT/'bin/flamed'),'rebuild']);audit(d)
   finally:d.close()
  (E/'s7-damage.json').write_text(json.dumps(reports,indent=2));print('s7-damage PASS four truncated disposable copies rejected or diagnosed; restored inventory audits healthy',flush=True)

if __name__=='__main__':
 lock=open('/run/lock/flamethrower-gate.lock','w');fcntl.flock(lock,fcntl.LOCK_EX)
 {'s3-repair':repair,'s7-gc':gc,'s2-submit':submit_case,'s3-backlog':backlog,'s7-damage':damage}[sys.argv[1]]()
