package service

import (
	"context"
	"encoding/hex"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const (
	channelCapacityNodesKey     = "new-api:capacity:nodes"
	channelCapacitySetsKey      = "new-api:capacity:sets"
	channelCapacityNodePrefix   = "new-api:capacity:node:"
	channelCapacityReapBatch    = 128
	channelCapacityReapInterval = 5 * time.Second
)

// Shared capacity owner/index protocol. The base member is c1:<node>:<boot>:<attempt>;
// a Key attribution suffix is parsed separately, so an optional suffix never
// makes the base owner unrecognizable.
const channelCapacityOwnerLua = `
local function uuid(value)
  local a,b,c,d,e=string.match(value or '', '^([0-9a-fA-F]+)-([0-9a-fA-F]+)-([0-9a-fA-F]+)-([0-9a-fA-F]+)-([0-9a-fA-F]+)$')
  return a and #a==8 and #b==4 and #c==4 and #d==4 and #e==12
end
local function capacityIdentity(member)
  local base=member
  local suffix=string.match(member,'|[0-9]+$')
  if suffix then base=string.sub(member,1,#member-#suffix) end
  local node,boot,attempt=string.match(base,'^c1:([^:]+):([^:]+):([^:]+)$')
  if not node or string.match(node,'[^0-9a-f]') or not uuid(boot) or not uuid(attempt) then return nil end
  local prefix='new-api:capacity:node:'..node
  return prefix..':current',prefix..':boots',prefix..':boot:'..boot..':owners',prefix..':seen',node,boot
end
local function capacityAllowed(member)
  local current,boots,index,seen,node,boot=capacityIdentity(member)
  -- Lua binds 'not' tighter than '==', so the comparison needs its own
  -- parentheses. Legacy untagged owners stay allowed; only a tagged member
  -- whose node boot fence names another boot is rejected.
  if not current then return string.sub(member,1,3)~='c1:' end
  local kind=redis.call('TYPE',current).ok
  if kind~='string' then return false end
  return redis.call('GET',current)==boot
end
local function nodeSetKey(node,key)
  return 'new-api:capacity:node:'..node..':set:'..key..':owners'
end
local function capacityIndex(key,member,expiry,ttl)
  local current,boots,index,seen,node,boot=capacityIdentity(member)
  if not current then return end
  redis.call('SADD','new-api:capacity:nodes',node)
  redis.call('SADD','new-api:capacity:sets',key)
  redis.call('SADD','new-api:capacity:node:'..node..':sets',key)
  redis.call('SADD',seen,boot)
  redis.call('SADD',boots,boot)
  redis.call('ZADD',index,expiry,cjson.encode({key,member}))
  redis.call('PEXPIRE',index,ttl+60000)
  local nodeSet=nodeSetKey(node,key)
  redis.call('ZADD',nodeSet,expiry,member)
  redis.call('PEXPIRE',nodeSet,ttl+60000)
end
local function capacityRemove(key,member)
  local removed=redis.call('ZREM',key,member)
  local current,boots,index,seen,node,boot=capacityIdentity(member)
  if index then
    redis.call('ZREM',index,cjson.encode({key,member}))
    local nodeSet=nodeSetKey(node,key)
    redis.call('ZREM',nodeSet,member)
    if redis.call('ZCARD',nodeSet)==0 then redis.call('DEL',nodeSet) end
    if redis.call('ZCARD',index)==0 then redis.call('DEL',index); redis.call('SREM',boots,boot) end
  end
  if redis.call('ZCARD',key)==0 then redis.call('DEL',key); redis.call('SREM','new-api:capacity:sets',key) end
  return removed
end
local function capacityReap(key,now)
  for _,member in ipairs(redis.call('ZRANGEBYSCORE',key,'-inf',now,'LIMIT',0,128)) do capacityRemove(key,member) end
end
local function capacityAdd(key,member,expiry,ttl)
  redis.call('ZADD',key,expiry,member); redis.call('PEXPIRE',key,ttl); capacityIndex(key,member,expiry,ttl)
end
`

type ChannelCapacityReconcileResult struct {
	ExpiredOwners     int `json:"expired_owners"`
	RetiredBootOwners int `json:"retired_boot_owners"`
}

var channelCapacityNodeRuntime = struct {
	sync.Mutex
	client  *redis.Client
	nodeHex string
	bootID  string
	ready   bool
}{bootID: channelPoolPolicies.bootID}

// ensureChannelCapacityNodeClaimed lazily establishes this process's boot
// fence on a given Redis client. Production startup claims eagerly before
// the listener opens; admission also calls this so a client swapped in after
// startup (or a test fixture without main) still fails closed only on real
// coordinator errors instead of every admission returning unavailable.
// A superseded boot (0) is never re-claimed.
func ensureChannelCapacityNodeClaimed(ctx context.Context, client *redis.Client) error {
	if client == nil {
		return errors.New("channel capacity Redis coordinator is unavailable")
	}
	node, boot := channelCapacityNodeHex(), channelPoolPolicies.bootID
	channelCapacityNodeRuntime.Lock()
	if channelCapacityNodeRuntime.ready && channelCapacityNodeRuntime.client == client &&
		channelCapacityNodeRuntime.nodeHex == node && channelCapacityNodeRuntime.bootID == boot {
		channelCapacityNodeRuntime.Unlock()
		return nil
	}
	channelCapacityNodeRuntime.Unlock()
	if node == "" || boot == "" {
		return errors.New("channel capacity requires NODE_NAME or hostname")
	}
	current, boots, seen, _ := channelCapacityNodeKeys(node, boot)
	claimed, err := channelCapacityNodeClaimScript.Run(ctx, client, []string{current, boots, seen, channelCapacityNodesKey}, boot, node).Int()
	if err != nil {
		return err
	}
	if claimed != 1 {
		return errChannelCapacityBootSuperseded
	}
	channelCapacityNodeRuntime.Lock()
	channelCapacityNodeRuntime.client, channelCapacityNodeRuntime.nodeHex, channelCapacityNodeRuntime.bootID, channelCapacityNodeRuntime.ready = client, node, boot, true
	channelCapacityNodeRuntime.Unlock()
	return nil
}

var errChannelCapacityBootSuperseded = errors.New("channel capacity node boot was superseded")

var channelCapacityNodeClaimScript = redis.NewScript(`
local function uuid(value)
  local a,b,c,d,e=string.match(value or '', '^([0-9a-fA-F]+)-([0-9a-fA-F]+)-([0-9a-fA-F]+)-([0-9a-fA-F]+)-([0-9a-fA-F]+)$')
  return a and #a==8 and #b==4 and #c==4 and #d==4 and #e==12
end
local kind=redis.call('TYPE',KEYS[1]).ok
local boots=redis.call('TYPE',KEYS[2]).ok
local seen=redis.call('TYPE',KEYS[3]).ok
local nodes=redis.call('TYPE',KEYS[4]).ok
if (kind~='string' and kind~='none') or (boots~='set' and boots~='none') or (seen~='set' and seen~='none') or (nodes~='set' and nodes~='none') then return -1 end
local current=nil
if kind=='string' then
  local value=redis.call('GET',KEYS[1])
  local stopped=string.match(value or '', '^stopped:(.+)$')
  current=stopped or value
  if not uuid(current) then return -1 end
end
if current and current~=ARGV[1] and redis.call('SISMEMBER',KEYS[3],ARGV[1])==1 then return 0 end
redis.call('SET',KEYS[1],ARGV[1]); redis.call('SADD',KEYS[2],ARGV[1]); redis.call('SADD',KEYS[3],ARGV[1]); redis.call('SADD',KEYS[4],ARGV[2])
return 1
`)

// A cursor-only page is a successful no-op. Negative integer replies are errors.
var channelCapacityReconcileSetScript = redis.NewScript(channelCapacityOwnerLua + `
local mode,targetNode,targetBoot=ARGV[2],ARGV[3],ARGV[4]
if targetNode~='' then
  local fence='new-api:capacity:node:'..targetNode..':current'
  if redis.call('TYPE',fence).ok~='string' then return {-2} end
  local value=redis.call('GET',fence)
  local stopped=string.match(value or '', '^stopped:(.+)$')
  local active=stopped or value
  if not uuid(active) then return {-2} end
  if mode=='shutdown' and value~='stopped:'..targetBoot then return {-1} end
  if mode~='shutdown' and value~=targetBoot then return {-1} end
end
local clock=redis.call('TIME'); local now=clock[1]*1000+math.floor(clock[2]/1000)
local page=redis.call('ZSCAN',KEYS[1],ARGV[1],'COUNT',128); local result={page[1]}
for i=1,#page[2],2 do
  local member,expiry=page[2][i],tonumber(page[2][i+1])
  local node,boot,attempt=string.match(string.gsub(member,'|[0-9]+$',''),'^[^:]+:([^:]+):([^:]+):([^:]+)$')
  local rawNode=string.match(member,'^c1:([0-9a-f]+):')
  local selected=targetNode=='' or rawNode==targetNode
  if selected and string.sub(member,1,3)=='c1:' and (not node or not uuid(boot) or not uuid(attempt)) then return {-2} end
  if selected then
    local expired=expiry<=now
    local current
    local frozen=false
    if rawNode and not expired then
      local currentKey='new-api:capacity:node:'..rawNode..':current'
      if redis.call('TYPE',currentKey).ok~='string' then return {-2} end
      local value=redis.call('GET',currentKey); local stopped=string.match(value or '', '^stopped:(.+)$'); current=stopped or value
      frozen=stopped~=nil
      if not uuid(current) then return {-2} end
    end
    -- A stopped fence is terminal for that boot: its owners are retired, never reindexed.
    local retired=mode~='shutdown' and current and (current~=boot or frozen)
    local ownShutdown=mode=='shutdown' and node==targetNode and boot==targetBoot
    if expired or retired or ownShutdown then
      if capacityRemove(KEYS[1],member)==1 and string.match(KEYS[1],'^new%-api:channel%-capacity:%d+$') then result[#result+1]=(retired and 'retired' or 'expired'); result[#result+1]=member end
    elseif current==boot and not frozen then
      capacityIndex(KEYS[1],member,expiry,math.max(1,expiry-now))
    end
  end
end
return result
`)

// Index scan validates only the requested node first. Missing capacity ZSETs are
// normal concurrent cleanup; bad live tuples/current values fail closed.
var channelCapacityReconcileIndexScript = redis.NewScript(channelCapacityOwnerLua + `return redis.call('ZSCAN',KEYS[1],ARGV[1],'COUNT',128)`)

func channelCapacityNodeHex() string {
	name := strings.TrimSpace(common.NodeName)
	if name == "" {
		name, _ = os.Hostname()
	}
	return hex.EncodeToString([]byte(strings.TrimSpace(name)))
}
func channelCapacityNodeKeys(node, boot string) (current, boots, seen, owners string) {
	base := channelCapacityNodePrefix + node
	return base + ":current", base + ":boots", base + ":seen", base + ":boot:" + boot + ":owners"
}
func channelCapacityNodeSetsKey(node string) string {
	return channelCapacityNodePrefix + node + ":sets"
}

func isChannelCapacitySetKey(key string) bool {
	if strings.HasPrefix(key, "new-api:channel-capacity-pool:") {
		parts := strings.Split(strings.TrimPrefix(key, "new-api:channel-capacity-pool:"), ":")
		if len(parts) != 2 {
			return false
		}
		_, a := strconv.Atoi(parts[0])
		_, b := strconv.ParseInt(parts[1], 10, 64)
		return a == nil && b == nil
	}
	for _, prefix := range []string{"new-api:channel-capacity:", "new-api:channel-capacity-incomplete:"} {
		if strings.HasPrefix(key, prefix) {
			_, err := strconv.Atoi(strings.TrimPrefix(key, prefix))
			return err == nil
		}
	}
	return false
}
func ownerIndexNode(key string) string {
	if !strings.HasPrefix(key, channelCapacityNodePrefix) || !strings.HasSuffix(key, ":owners") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(key, channelCapacityNodePrefix), ":")
	if len(parts) != 4 || parts[1] != "boot" {
		return ""
	}
	return parts[0]
}

// validateChannelCapacityOwnerIndexes checks every per-boot owner index the
// protocol writes. An index tuple is the cjson array {capacityKey, owner}
// whose owner must name the node the index belongs to; anything the reader
// cannot decode proves the evidence is damaged, so the refresh fails closed
// instead of reporting counts it cannot stand behind.
func validateChannelCapacityOwnerIndexes(ctx context.Context, client *redis.Client) error {
	var cursor uint64
	for {
		keys, next, err := client.Scan(ctx, cursor, channelCapacityNodePrefix+"*:boot:*:owners", channelCapacityReapBatch).Result()
		if err != nil {
			return err
		}
		for _, key := range keys {
			node := ownerIndexNode(key)
			if node == "" {
				continue
			}
			var indexCursor uint64
			for {
				page, indexNext, err := client.ZScan(ctx, key, indexCursor, "*", channelCapacityReapBatch).Result()
				if err != nil {
					return err
				}
				// ZScan returns member, score pairs.
				for i := 0; i+1 < len(page); i += 2 {
					var tuple []string
					if err := common.UnmarshalJsonStr(page[i], &tuple); err != nil || len(tuple) != 2 {
						return errors.New("channel capacity owner index tuple is malformed")
					}
					if !strings.HasPrefix(tuple[1], "c1:") {
						return errors.New("channel capacity owner index tuple is malformed")
					}
					rawNode, _, _ := strings.Cut(strings.TrimPrefix(tuple[1], "c1:"), ":")
					if rawNode != node {
						return errors.New("channel capacity owner index tuple names another node")
					}
				}
				indexCursor = indexNext
				if indexCursor == 0 {
					break
				}
			}
		}
		cursor = next
		if cursor == 0 {
			break
		}
	}
	return nil
}

// channelCapacityKeyTouchedByNode reports whether any boot index of this node
// still records an owner for this capacity key. A non-zset key that no surviving
// node index mentions is damaged state outside the node's ownership, so a
// targeted startup/shutdown leaves it for the global refresh to reject.
func channelCapacityKeyTouchedByNode(ctx context.Context, client *redis.Client, node, key string) bool {
	if ok, err := client.SIsMember(ctx, channelCapacityNodeSetsKey(node), key).Result(); err == nil && ok {
		return true
	}
	boots, err := client.SMembers(ctx, channelCapacityNodePrefix+node+":boots").Result()
	if err != nil {
		return true
	}
	pattern := "*" + key + "*"
	for _, boot := range boots {
		var cursor uint64
		for range 32 {
			page, next, err := client.ZScan(ctx, channelCapacityNodePrefix+node+":boot:"+boot+":owners", cursor, pattern, channelCapacityReapBatch).Result()
			if err != nil {
				return true
			}
			if len(page) > 0 {
				return true
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}
	return false
}

func reconcileChannelCapacitySet(ctx context.Context, client *redis.Client, key, targetNode, targetBoot, mode string) ([]string, []string, error) {
	kind, err := client.Type(ctx, key).Result()
	if errors.Is(err, redis.Nil) || kind == "none" {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if kind != "zset" {
		// A targeted startup/shutdown only owns keys touched by this node. A
		// damaged key nobody in the index references is left for the global
		// refresh to reject instead of blocking another node's boot.
		if targetNode != "" && !channelCapacityKeyTouchedByNode(ctx, client, targetNode, key) {
			return nil, nil, nil
		}
		return nil, nil, errors.New("channel capacity key has unexpected Redis type")
	}
	var cursor uint64
	var retired, expired []string
	for {
		page, err := channelCapacityReconcileSetScript.Run(ctx, client, []string{key}, cursor, mode, targetNode, targetBoot).Slice()
		if err != nil {
			return nil, nil, err
		}
		if len(page) == 0 {
			return nil, nil, errors.New("empty channel capacity reply")
		}
		if code, ok := page[0].(int64); ok {
			if code == -1 {
				return nil, nil, errors.New("channel capacity boot was superseded")
			}
			return nil, nil, errors.New("channel capacity state is incomplete")
		}
		text, ok := page[0].(string)
		if !ok {
			return nil, nil, errors.New("invalid capacity cursor")
		}
		next, err := strconv.ParseUint(text, 10, 64)
		if err != nil {
			return nil, nil, err
		}
		for i := 1; i+1 < len(page); i += 2 {
			status, statusOK := page[i].(string)
			owner, ownerOK := page[i+1].(string)
			if !statusOK || !ownerOK {
				return nil, nil, errors.New("invalid capacity owner tuple")
			}
			if status == "retired" {
				retired = append(retired, owner)
			} else {
				expired = append(expired, owner)
			}
		}
		if next == 0 {
			return retired, expired, nil
		}
		cursor = next
	}
}

func reconcileChannelCapacity(ctx context.Context, client *redis.Client, targetNode, targetBoot, mode string) (ChannelCapacityReconcileResult, error) {
	var result ChannelCapacityReconcileResult
	seen := make(map[string]string)
	process := func(key string) error {
		retired, expired, err := reconcileChannelCapacitySet(ctx, client, key, targetNode, targetBoot, mode)
		if err != nil {
			return err
		}
		for _, owner := range retired {
			base, _, _ := strings.Cut(owner, "|")
			seen[key+":"+base] = "retired"
		}
		for _, owner := range expired {
			base, _, _ := strings.Cut(owner, "|")
			if seen[key+":"+base] == "" {
				seen[key+":"+base] = "expired"
			}
		}
		return nil
	}
	// Owner indexes are the per-boot record of who holds a slot. A tuple the
	// reader cannot parse, or one that names a node other than the index it
	// lives in, is damaged state: the refresh cannot prove the cleanup it
	// reports, so it fails closed rather than answering with counts.
	if err := validateChannelCapacityOwnerIndexes(ctx, client); err != nil {
		return ChannelCapacityReconcileResult{}, err
	}
	for _, pattern := range []string{"new-api:channel-capacity:[0-9]*", "new-api:channel-capacity-pool:*", "new-api:channel-capacity-incomplete:[0-9]*"} {
		var cursor uint64
		for {
			keys, next, err := client.Scan(ctx, cursor, pattern, channelCapacityReapBatch).Result()
			if err != nil {
				return ChannelCapacityReconcileResult{}, err
			}
			for _, key := range keys {
				if isChannelCapacitySetKey(key) {
					if err := process(key); err != nil {
						return ChannelCapacityReconcileResult{}, err
					}
				}
			}
			cursor = next
			if cursor == 0 {
				break
			}
		}
	}
	for _, kind := range seen {
		if kind == "retired" {
			result.RetiredBootOwners++
		} else {
			result.ExpiredOwners++
		}
	}
	return result, nil
}

// ReconcileChannelCapacity is the only service boundary used by Team 6.
func ReconcileChannelCapacity(ctx context.Context) (ChannelCapacityReconcileResult, error) {
	if !common.RedisEnabled {
		return ChannelCapacityReconcileResult{}, nil
	}
	if common.RDB == nil {
		return ChannelCapacityReconcileResult{}, errors.New("channel capacity Redis coordinator is unavailable")
	}
	return reconcileChannelCapacity(ctx, common.RDB, "", "", "")
}
func InitChannelCapacityNode(ctx context.Context) error {
	if !common.RedisEnabled {
		return nil
	}
	client := common.RDB
	if client == nil {
		return errors.New("channel capacity Redis coordinator is unavailable")
	}
	node, boot := channelCapacityNodeHex(), channelPoolPolicies.bootID
	if node == "" {
		return errors.New("channel capacity requires NODE_NAME or hostname")
	}
	current, boots, seen, _ := channelCapacityNodeKeys(node, boot)
	claimed, err := channelCapacityNodeClaimScript.Run(ctx, client, []string{current, boots, seen, channelCapacityNodesKey}, boot, node).Int()
	if err != nil {
		return err
	}
	if claimed != 1 {
		return errChannelCapacityBootSuperseded
	}
	channelCapacityNodeRuntime.Lock()
	channelCapacityNodeRuntime.client, channelCapacityNodeRuntime.nodeHex, channelCapacityNodeRuntime.bootID, channelCapacityNodeRuntime.ready = client, node, boot, true
	channelCapacityNodeRuntime.Unlock()
	if _, err := reconcileChannelCapacity(ctx, client, node, boot, "startup"); err != nil {
		return err
	}
	active, err := client.Get(ctx, current).Result()
	if err != nil || active != boot {
		return errChannelCapacityBootSuperseded
	}
	return nil
}

var channelCapacityStopBootScript = redis.NewScript(`local current=redis.call('GET',KEYS[1]);local stopped='stopped:'..ARGV[1];if current==stopped then return 1 end;if current~=ARGV[1] then return 0 end;redis.call('SET',KEYS[1],stopped);return 1`)

func ShutdownChannelCapacityNode(ctx context.Context) error {
	if !common.RedisEnabled {
		return nil
	}
	if common.RDB == nil {
		return errors.New("channel capacity Redis coordinator is unavailable")
	}
	node, boot := channelCapacityNodeHex(), channelPoolPolicies.bootID
	current, _, _, _ := channelCapacityNodeKeys(node, boot)
	stopped, err := channelCapacityStopBootScript.Run(ctx, common.RDB, []string{current}, boot).Int()
	if err != nil {
		return err
	}
	if stopped != 1 {
		return errChannelCapacityBootSuperseded
	}
	_, err = reconcileChannelCapacity(ctx, common.RDB, node, boot, "shutdown")
	return err
}
func StartChannelCapacityReaper(ctx context.Context) {
	go func() {
		ticker := time.NewTicker(channelCapacityReapInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if !common.RedisEnabled || common.RDB == nil {
					continue
				}
				_, _ = ReconcileChannelCapacity(ctx)
			}
		}
	}()
}
