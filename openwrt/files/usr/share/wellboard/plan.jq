include "names";
def number_in($lo;$hi): type=="number" and floor==. and . >= $lo and . <= $hi;
def devices: type=="array" and length>0 and all(.[];name and .!="lo") and length==(unique|length);
def wan: keys==["network","table"] and (.network|name) and (.table|number_in(1;252) and .!=196 and .!=200);

# Only compiler-attested non-mesh plans may omit mesh.
def standalone: .contract.standalone == true and .mesh == [];
def single_wan: standalone and .contract.wan_binding_ids==[] and has("wan2") and .wan2 == null;
def ids: type=="array" and all(.[];id_ok) and length==(unique|length);
def guard_mac:
  mac and .!="00:00:00:00:00:00" and
  (explode | all(.[]; .==58 or digit or (.>=97 and .<=102)) and (.[1] | IN(48,50,52,54,56,97,99,101)));
def guard_ipv4:
  type=="string" and length>=7 and length<=15 and
  (split(".") | length==4 and all(.[];
    length>=1 and length<=3 and (explode|all(.[];digit)) and
    (length==1 or .[0:1]!="0") and (tonumber<=255)));
def device_guards:
  type=="array" and all(.[]; type=="object" and
    (keys==["mac"] or (keys==["ipv4","mac"] and (.ipv4|guard_ipv4))) and (.mac|guard_mac))
  and ([.[].mac] | length==(unique|length))
  and ([.[] | .ipv4 // empty] | length==(unique|length));
def contract:
  ((has("standalone")|not) or (.standalone==true and .mesh_mode=="legacy_exact" and (.wan_binding_ids|length)<=2 and .bypass_rule_ids==[])) and (del(.standalone,.device_guards)|keys)==["bypass_rule_ids","fail_closed","mesh_mask","mesh_mode","mwan_mask","owned_mask","profile_id","revision","wan_binding_ids"]
  and (.profile_id|id_ok) and (.revision|number_in(1;9007199254740991))
  and (.mesh_mode=="legacy_exact" or .mesh_mode=="masked") and .fail_closed==true
  and .owned_mask==983040 and .mwan_mask==16128 and .mesh_mask==255
  and (.wan_binding_ids|ids) and (.bypass_rule_ids|ids)
  and ((has("device_guards")|not) or (.device_guards|device_guards));
# Resolve only against the operator's local inventory; never treat IDs as nft syntax.
if has("profile_id") then
  . as $c | $site[0] as $s |
  if contract and ($site|length)==1 and ($s.bypass|type)=="object"
     and all(.wan_binding_ids[]; .==$s.wan1.network or .==$s.wan2.network)
  then $s + {contract:$c, bypass:[$c.bypass_rule_ids[] | $s.bypass[.]],
             mode:(if .mesh_mode=="legacy_exact" then "exact" else "masked" end)}
  else error("invalid or unresolved NetworkPlan v0") end
else . end |
if ((has("contract")|not) or ((.contract|contract) and
   (. as $s | all(.contract.wan_binding_ids[]; .==$s.wan1.network or .==$s.wan2.network)))) and (del(.contract,.redirect)|keys)==["bypass","dns","ipv6","lan","mesh","meshFailClosedApproved","mode","port","version","wan1","wan2"] and .version==1 and .meshFailClosedApproved==true
   and (.lan|devices) and ((.mesh|devices) or standalone) and ((.lan+.mesh)|length==(unique|length))
   and (.bypass|type=="array" and all(.[];mac))
   and (.mode=="exact" or .mode=="masked") and (.ipv6|type=="boolean")
   and (.port|number_in(1024;65535)) and .port!=.dns and (.dns==0 or (.dns|number_in(1024;65535)))
   and ((has("redirect")|not) or (.redirect|number_in(1024;65535)) and .redirect!=.port and .redirect!=.dns)
   and (.wan1|wan) and (single_wan or ((.wan2|type)=="object" and (.wan2|wan) and .wan1.table!=.wan2.table and .wan1.network!=.wan2.network))
then . else error("invalid NetworkPlan v1") end
