package prefs

// Events a Telegram notice may tell of. Each has a switch of its own.
const (
	TellOffline    = "offline"    // a node does not answer
	TellAttack     = "attack"     // a node is under attack
	TellRemnanode  = "remnanode"  // Remnanode has stopped
	TellSpace      = "space"      // a disk or the memory is about to end
	TellProtect    = "protect"    // the protection of a node or CrowdSec fails
	TellClientBan  = "clientban"  // a node has banned the address of a client
	TellClientList = "clientlist" // the address of a client is in a block list
	TellRussian    = "russian"    // clients go to Russian addresses
	TellPackages   = "packages"   // security updates are out
	TellLogin      = "login"      // someone signed in from a new address
	TellBackup     = "backup"     // no backup was made
	TellCert       = "cert"       // a certificate is issued, or is not
	TellChanges    = "changes"    // the rules of a set have changed
	TellErrors     = "errors"     // a rule set or a mirror does not update
)

// tellByDefault: news of the servers is on where waiting costs something.
var tellByDefault = map[string]bool{
	TellOffline: true, TellAttack: true, TellRemnanode: true, TellSpace: true, TellProtect: true, TellClientBan: true, TellClientList: true,
	TellRussian: false, TellPackages: false,
	TellLogin: true, TellBackup: true, TellCert: true,
	TellChanges: true, TellErrors: false,
}

// IsNotice tells whether there is such an event.
func IsNotice(kind string) bool {
	_, ok := tellByDefault[kind]
	return ok
}

// Tells says whether to write to Telegram about an event.
func (p Prefs) Tells(kind string) bool {
	if on, ok := p.Notices[kind]; ok {
		return on
	}
	switch kind { // the two switches there were before 1.2.0
	case TellErrors:
		return p.NotifyErrors
	case TellAttack:
		return !p.AttacksOff
	}
	return tellByDefault[kind]
}

// AllNotices is every event with its switch.
func (p Prefs) AllNotices() map[string]bool {
	out := make(map[string]bool, len(tellByDefault))
	for k := range tellByDefault {
		out[k] = p.Tells(k)
	}
	return out
}

// SetNotice turns an event on or off.
func (p *Prefs) SetNotice(kind string, on bool) {
	m := make(map[string]bool, len(p.Notices)+1)
	for k, v := range p.Notices {
		m[k] = v
	}
	m[kind] = on
	p.Notices = m
}
