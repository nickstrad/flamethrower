#!/usr/bin/env python3
"""Owned real-process fixtures. No shared services or Pis are modified."""
import os,sys,pathlib,tempfile,subprocess,json,time,uuid,socket,urllib.request,urllib.error,signal,fcntl,http.server,http.client,threading,shutil
ROOT=pathlib.Path.cwd(); S=ROOT/'agent_work/adversarial/sol'; E=S/'evidence'
def port():
 with socket.socket() as s:s.bind(('127.0.0.1',0));return s.getsockname()[1]
def wait(fn,seconds=30,label='condition'):
 end=time.monotonic()+seconds
 while time.monotonic()<end:
  v=fn()
  if v:return v
  time.sleep(.05)
 raise AssertionError('deadline/missed barrier: '+label)
def request(url,method='GET',data=None,token=None):
 headers={}
 if data is not None:headers['Content-Type']='application/json';data=json.dumps(data).encode()
 if token:headers['Authorization']='Bearer '+token
 req=urllib.request.Request(url,method=method,data=data,headers=headers)
 try:
  with urllib.request.urlopen(req,timeout=15) as r:return r.status,dict(r.headers),r.read()
 except urllib.error.HTTPError as e:return e.code,dict(e.headers),e.read()
class Cluster:
 def __init__(self,name,extra=None,proxy=None):
  self.w=pathlib.Path(tempfile.mkdtemp(prefix='flamethrower-sol-'+name+'-'));self.id='sol_'+uuid.uuid4().hex[:12];self.procs={};self.files=[];self.units=[]
  self.env=dict(os.environ,FLAME_PG_SCHEMA=self.id,FLAME_S3_PREFIX=self.id,FLAME_LISTEN='127.0.0.1:'+str(port()),FLAME_API_TOKEN=uuid.uuid4().hex,FLAME_JOIN_TOKEN=uuid.uuid4().hex,FLAME_METRICS_LISTEN='127.0.0.1:'+str(port()))
  self.env['FLAME_URL']='http://'+self.env['FLAME_LISTEN']
  if extra:self.env.update(extra)
  if proxy:self.env['FLAME_S3_ADVERTISED_ENDPOINT']=proxy
  self.url=self.env['FLAME_URL'];self.token=self.env['FLAME_API_TOKEN'];self.join=self.env['FLAME_JOIN_TOKEN']
  self.cli_bin=ROOT/'bin/flame'
 def start(self):
  self.cmd([str(ROOT/'bin/flamed'),'migrate']);self.spawn('flamed',[str(ROOT/'bin/flamed'),'serve'])
  wait(lambda:self.health(),20,'flamed ready');self.cli('image','push','sol:x86','images/out/x86_64')
  return self
 def health(self):
  try:return request(self.url+'/v1/healthz')[0]==200
  except Exception:return False
 def cmd(self,args,env=None,check=True,timeout=120):
  p=subprocess.run(args,cwd=ROOT,env=env or self.env,capture_output=True,timeout=timeout)
  if check and p.returncode:raise AssertionError((args,p.returncode,p.stdout.decode(errors='replace'),p.stderr.decode(errors='replace')))
  return p
 def cli(self,*args,check=True):return self.cmd([str(self.cli_bin),*args],check=check)
 def api(self,path,method='GET',data=None,agent=False):return request(self.url+path,method,data,self.join if agent else self.token)
 def sql(self,query):
  p=self.cmd(['psql',self.env['FLAME_PG_URL'],'-XqAt','-c',f'SET search_path={self.id}; {query}']);return p.stdout.decode().strip()
 def job(self,j):
  st,h,b=self.api('/v1/jobs/'+j);assert st==200,(st,b);return json.loads(b)
 def submit(self,command='echo fixture > out/x',arch=None,image='sol:x86',**kwargs):
  j=uuid.uuid4().hex;body={'image':image,'command':['sh','-c',command],**kwargs}
  if arch:body['arch']=arch
  st,h,b=self.api('/v1/jobs/'+j,'PUT',body)
  return j,st,json.loads(b)
 def success(self,j,seconds=90):
  job=wait(lambda:(x if (x:=self.job(j))['state'] in ['SUCCEEDED','FAILED','CANCELLED'] else None),seconds,'terminal '+j)
  assert job['state']=='SUCCEEDED',job
  dest=self.w/('result-'+j);self.cli('job','result',j,'--extract',str(dest));return dest
 def spawn(self,name,args,env=None):
  log=open(self.w/(name+'.log'),'wb');self.files.append(log)
  p=subprocess.Popen(args,cwd=ROOT,env=env or self.env,stdout=log,stderr=subprocess.STDOUT);self.procs[name]=p;(self.w/(name+'.pid')).write_text(str(p.pid));return p
 def agent(self,name,flags=(),service=False,envextra=None,binary=None):
  env=dict(self.env,FLAME_STATE_DIR=str(self.w/'state'/name),FLAME_NODE_NAME=self.id+'-'+name,**(envextra or {}))
  args=[str(binary or ROOT/'bin/flame-agent'),'--vcpus','1','--mem-mib','512',*flags]
  if not service:return self.spawn(name,args,env)
  unit='flame-sol-'+self.id+'-'+name;self.units.append(unit)
  command=['systemd-run','--quiet','--unit',unit,'-p','Delegate=yes','-p','WorkingDirectory='+str(ROOT),'-p','StandardOutput=append:'+str(self.w/(name+'.log')),'-p','StandardError=append:'+str(self.w/(name+'.log'))]
  for k in ['FLAME_URL','FLAME_JOIN_TOKEN','FLAME_STATE_DIR','FLAME_NODE_NAME']:
   command+=['--setenv='+k+'='+env[k]]
  self.cmd(command+args+['--cgroup-root','self'])
  pid=int(wait(lambda:self.cmd(['systemctl','show','-p','MainPID','--value',unit]).stdout.decode().strip(),10));assert pid>0
  (self.w/(name+'.pid')).write_text(str(pid));self.procs[name]=pid;return pid
 def pid(self,name):return int((self.w/(name+'.pid')).read_text())
 def stop(self,name,sig=signal.SIGTERM):
  if name not in self.procs:return
  p=self.procs[name];pid=self.pid(name)
  if isinstance(p,subprocess.Popen) and p.poll() is not None:return
  proc=pathlib.Path(f'/proc/{pid}')
  if proc.exists():
   assert (proc/'cwd').resolve()==ROOT,('refuse signal wrong cwd',pid)
   assert (proc/'exe').resolve().name in ['flame-agent','flamed','flame','capture-agent'],('refuse signal exe',pid)
   print('signal owned PID',pid,sig,'cwd',ROOT,flush=True);os.kill(pid,sig)
   if isinstance(p,subprocess.Popen):p.wait(timeout=40)
   else:wait(lambda:not proc.exists(),40,'service departure')
 def close(self):
  for name in reversed(list(self.procs)):self.stop(name)
  for f in self.files:f.close()
  print('fixture',self.w,'schema/prefix',self.id,flush=True)
  # Keep owned evidence and directories for inspection; no shared state cleanup.
 def __enter__(self):return self.start()
 def __exit__(self,*args):self.close()
def cgroup_pids(cg):
 out=[]
 for f in cg.glob('**/cgroup.procs'):
  for n in f.read_text().split():out.append(int(n))
 return out

def left_down():
 with Cluster('leftdown') as c:
  j,st,_=c.submit('sleep 15; echo survived-retry > out/x');assert st==200
  a=c.agent('dead')
  cg=pathlib.Path('/sys/fs/cgroup/flamethrower/agent-'+c.id+'-dead')
  def vm():
   for pid in cgroup_pids(cg):
    try:
     if pathlib.Path(f'/proc/{pid}/comm').read_text().strip()=='firecracker':return pid
    except FileNotFoundError:pass
  vpid=wait(vm,40,'VMM creation')
  arow=c.sql(f"select attempt_id||' '||command_started from attempts where job_id='{j}'")
  assert arow.endswith(' false') or arow.endswith(' f'),'missed pre-started-heartbeat barrier '+arow
  before=[str(p.relative_to(c.w)) for p in (c.w/'state/dead/attempts').rglob('*')]
  assert before,'no attempt directory'
  print('VMM',vpid,'DB pre-start',arow,'attempt inventory',before,flush=True)
  c.stop('dead',signal.SIGKILL)
  wait(lambda:not pathlib.Path(f'/proc/{vpid}').exists(),5,'VMM dies after parent')
  wait(lambda:not cgroup_pids(cg),5,'attempt cgroup empty')
  # Process-only registration is a real control-plane client; it cannot receive a VM job.
  nid,sid=uuid.uuid4().hex,uuid.uuid4().hex
  st,_,b=c.api(f'/v1/nodes/{nid}/sessions/{sid}','PUT',{'name':'process-only','arch':'amd64','capabilities':[],'fc_version':'','capacity':{'vcpus':1,'mem_mib':512,'disk_mib':8192}},agent=True);assert st==200,(st,b)
  st,_,b=c.api(f'/v1/sessions/{sid}/claims/{uuid.uuid4().hex}','PUT',{'free':{'vcpus':1,'mem_mib':512,'disk_mib':8192}},agent=True);assert st==200,(st,b)
  assert c.sql(f"select count(*) from attempts where node_id='{nid}'")=='0'
  c.agent('survivor');out=c.success(j,90);assert(out/'x').read_bytes()==b'survived-retry\n'
  after=[str(p.relative_to(c.w)) for p in (c.w/'state/dead/attempts').rglob('*')]
  cgleft=[str(p) for p in cg.glob('attempt-*')]
  record={'job':j,'attempt':arow.split()[0],'pre_started_heartbeat':arow,'vmm_gone':not pathlib.Path(f'/proc/{vpid}').exists(),'cgroup_empty':not cgroup_pids(cg),'before':before,'while_left_down':after,'left_cgroups':cgleft,'process_only_grants':0}
  (E/'left-down-first.json').write_text(json.dumps(record,indent=2));print(json.dumps(record),flush=True)
  c.agent('dead');wait(lambda:not list((c.w/'state/dead/attempts').glob('*')),15,'restart removes directories')
  record['after_restart']=list(str(p) for p in (c.w/'state/dead/attempts').glob('*'))
  (E/'left-down.json').write_text(json.dumps(record,indent=2));(E/('left-down-'+c.id+'.json')).write_text(json.dumps(record,indent=2))
  if after or cgleft:print('OBSERVED CONTRACT BREAK: left-down node retains attempt directory/cgroup; restart cleans',flush=True)

def placement():
 with Cluster('placement') as c:
  jobs=[]
  for arch in ['amd64','any']:
   j,st,b=c.submit('uname -m > out/arch',arch=arch);assert st==200,(st,b);jobs.append(j)
  bad,st,b=c.submit(arch='arm64');assert st==400,(st,b)
  assert c.sql(f"select count(*) from jobs where job_id='{bad}'")=='0'
  assert bad not in c.cli('debug','bucket-ls','jobs/').stdout.decode()
  time.sleep(1)
  for j in jobs:assert c.job(j)['state']=='PENDING' and not c.job(j).get('attempts'),c.job(j)
  pid=c.agent('svc',service=True)
  unit=c.units[-1];cg=c.cmd(['systemctl','show','-p','ControlGroup','--value',unit]).stdout.decode().strip()
  assert c.cmd(['systemctl','show','-p','Delegate','--value',unit]).stdout.strip()==b'yes'
  image=json.loads((ROOT/'images/out/x86_64/image.json').read_text())
  for j in jobs:
   out=c.success(j);assert(out/'arch').read_bytes()==b'x86_64\n';job=c.job(j)
   spec=job['spec'];assert spec['image']['archs']['amd64']['kernel']=='sha256:'+image['kernel_sha256'],spec
   assert spec['image']['archs']['amd64']['rootfs']=='sha256:'+image['rootfs_sha256'],spec
  # Declare ARM without executing it: reuse the manifest's immutable blobs in this placement-only fixture.
  st,_,b=c.api('/v1/images/sol/tags/x86');assert st==200,(st,b)
  manifest=json.loads(b)
  print('image API',manifest,flush=True)
  if 'manifest' in manifest:manifest=manifest['manifest']
  archimg=manifest['archs']['amd64']
  st,_,b=c.api('/v1/images/sol/tags/multi','PUT',{'init_contract':1,'archs':{'amd64':archimg,'arm64':archimg}});assert st==200,(st,b)
  j,st,b=c.submit(arch='arm64',image='sol:multi');assert st==200,(st,b)
  time.sleep(3);job=c.job(j);assert job['state']=='PENDING' and job['wait_reason']=='no_eligible_node' and not job.get('attempts'),job
  c.cli('job','cancel',j)
  print('placement PASS jobs',jobs,'impossible',bad,'ARM pending',j,'service',unit,'pid',pid,'cgroup',cg,flush=True)

if __name__=='__main__':
 case=sys.argv[1]
 lock=open('/run/lock/flamethrower-gate.lock','w');fcntl.flock(lock,fcntl.LOCK_EX)
 {'s4-left-down':left_down,'s5-placement':placement}[case]()
