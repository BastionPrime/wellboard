def name: type=="string" and test("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}\\z");
def number_in($lo;$hi): type=="number" and floor==. and . >= $lo and . <= $hi;
def devices: type=="array" and length>0 and all(.[];name and .!="lo") and length==(unique|length);
def wan: keys==["network","table"] and (.network|name) and (.table|number_in(1;252) and .!=196 and .!=200);
def id_ok: type=="string" and test("^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}\\z");
def ids: type=="array" and all(.[];id_ok) and length==(unique|length);
def contract:
  keys==["bypass_rule_ids","fail_closed","mesh_mask","mesh_mode","mwan_mask","owned_mask","profile_id","revision","wan_binding_ids"]
  and (.profile_id|id_ok) and (.revision|number_in(1;9007199254740991))
  and (.mesh_mode=="legacy_exact" or .mesh_mode=="masked") and .fail_closed==true
  and .owned_mask==983040 and .mwan_mask==16128 and .mesh_mask==255
  and (.wan_binding_ids|ids) and (.bypass_rule_ids|ids);
# Resolve only against the operator's local inventory; never treat IDs as nft syntax.
if has("profile_id") then
  . as $c | $site[0] as $s |
  if contract and ($site|length)==1 and ($s.bypass|type)=="object"
     and all(.wan_binding_ids[]; .==$s.wan1.network or .==$s.wan2.network)
  then $s + {contract:$c, bypass:[$c.bypass_rule_ids[] | $s.bypass[.]],
             mode:(if .mesh_mode=="legacy_exact" then "exact" else "masked" end)}
  else error("invalid or unresolved NetworkPlan v0") end
else . end |
if ((has("contract")|not) or (.contract|contract)) and (del(.contract,.redirect)|keys)==["bypass","dns","ipv6","lan","mesh","meshFailClosedApproved","mode","port","version","wan1","wan2"] and .version==1 and .meshFailClosedApproved==true
   and (.lan|devices) and (.mesh|devices) and ((.lan+.mesh)|length==(unique|length))
   and (.bypass|type=="array" and all(.[];test("^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}\\z")))
   and (.mode=="exact" or .mode=="masked") and (.ipv6|type=="boolean")
   and (.port|number_in(1024;65535)) and .port!=.dns and (.dns==0 or (.dns|number_in(1024;65535)))
   and ((has("redirect")|not) or (.redirect|number_in(1024;65535)) and .redirect!=.port and .redirect!=.dns)
   and (.wan1|wan) and (.wan2|wan) and .wan1.table!=.wan2.table and .wan1.network!=.wan2.network
then . else error("invalid NetworkPlan v1") end
