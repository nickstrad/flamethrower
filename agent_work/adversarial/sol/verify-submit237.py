#!/usr/bin/env python3
"""Independently compare a completed submit case's retrieved tar to its expected fixture."""
import hashlib,json,os,pathlib,re,subprocess,tempfile
root=pathlib.Path.cwd();e=root/'agent_work/adversarial/sol/evidence/237'
v=json.loads((e/'s2-submit.json').read_text());job=v['original_spec']['job_id'];winner=v['final_job']['winner']
log=(e/'submit-window-final.log').read_text();prefix=re.findall(r'schema/prefix (sol_[0-9a-f]+)',log)[-1]
env=dict(os.environ,FLAME_S3_ENDPOINT='http://127.0.0.1:38333',FLAME_S3_BUCKET='flamethrower-sol',FLAME_S3_PREFIX=prefix,FLAME_S3_ACCESS_KEY='flamed',FLAME_S3_SECRET_KEY='flamed-dev-secret')
key=f'jobs/{job}/attempts/{winner}/output.tar'
actual=subprocess.check_output([str(root/'bin/sol-storetool'),'get',key],env=env)
with tempfile.TemporaryDirectory(prefix='flamethrower-sol237-expected-') as d:
 pathlib.Path(d,'x').write_bytes(b'original-pin\n')
 expected=subprocess.check_output([str(root/'bin/flame'),'debug','pack-sha',d]).decode().split()[0]
actual_digest='sha256:'+hashlib.sha256(actual).hexdigest()
assert actual_digest==expected,(actual_digest,expected)
result=json.loads(subprocess.check_output([str(root/'bin/sol-storetool'),'get',f'jobs/{job}/result.json'],env=env))
assert result['output_digest']==expected,result
record={'job':job,'winner':winner,'prefix':prefix,'expected_fixture_digest':expected,'retrieved_output_digest':actual_digest,'result_digest':result['output_digest'],'retrieved_bytes':len(actual)}
(e/'submit-fixture-hash.json').write_text(json.dumps(record,indent=2)+'\n')
print('Submit original-fixture hash PASS:',actual_digest,'bytes',len(actual))
