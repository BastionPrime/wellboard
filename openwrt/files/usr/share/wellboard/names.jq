# OpenWrt jq has no Oniguruma. Check ASCII code points, including embedded NUL.
def digit: .>=48 and .<=57;
def alnum: digit or (.>=65 and .<=90) or (.>=97 and .<=122);
def identifier($max; $leading_underscore):
  type=="string" and length>0 and length<=$max and
  (explode | (.[0] | alnum or ($leading_underscore and .==95)) and
   all(.[]; alnum or .==95 or .==46 or .==45));
def name: identifier(15;true);
def id_ok: identifier(64;false);
def mac:
  type=="string" and length==17 and
  (split(":") | length==6 and all(.[]; length==2 and
    all(explode[]; digit or (.>=65 and .<=70) or (.>=97 and .<=102))));
