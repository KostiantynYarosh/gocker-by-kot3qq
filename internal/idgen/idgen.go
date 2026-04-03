// Package idgen generates container/image IDs and random human-friendly names.
package idgen

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
)

// adjectives and nouns used to generate friendly container names like "happy_einstein".
var adjectives = []string{
	"admiring", "adoring", "affectionate", "agitated", "amazing",
	"angry", "awesome", "blissful", "bold", "boring",
	"brave", "busy", "charming", "clever", "cool",
	"compassionate", "competent", "confident", "cranky", "crazy",
	"dazzling", "determined", "distracted", "dreamy", "eager",
	"ecstatic", "elastic", "elated", "elegant", "eloquent",
	"epic", "exciting", "fervent", "festive", "flamboyant",
	"focused", "friendly", "frosty", "funny", "gallant",
	"gifted", "goofy", "gracious", "great", "happy",
	"hardcore", "heuristic", "hopeful", "hungry", "infallible",
	"inspiring", "intelligent", "interesting", "jovial", "keen",
	"kind", "laughing", "loving", "lucid", "magical",
	"modest", "musing", "mystifying", "naughty", "nervous",
	"nice", "nifty", "nostalgic", "objective", "optimistic",
	"peaceful", "pedantic", "pensive", "practical", "priceless",
	"quirky", "quizzical", "relaxed", "reverent", "romantic",
	"sad", "serene", "sharp", "silly", "sleepy",
	"stoic", "strange", "stupefied", "suspicious", "sweet",
	"tender", "thirsty", "trusting", "unruffled", "upbeat",
	"vibrant", "vigilant", "vigorous", "wizardly", "wonderful",
	"xenodochial", "youthful", "zealous", "zen",
}

var nouns = []string{
	"albattani", "allen", "almeida", "antonelli", "archimedes",
	"ardinghelli", "aryabhata", "austin", "babbage", "banach",
	"banzai", "bardeen", "bartik", "bassi", "beaver",
	"bell", "benz", "bhabha", "bhaskara", "black",
	"blackburn", "blackwell", "bohr", "booth", "borg",
	"bose", "boyd", "brahmagupta", "brattain", "brown",
	"buck", "burnell", "cannon", "carson", "cartwright",
	"cerf", "chandrasekhar", "chaplygin", "chatelet", "chatterjee",
	"chebyshev", "cohen", "chaum", "clarke", "colden",
	"cori", "cray", "curran", "curie", "darwin",
	"davinci", "dewdney", "dhawan", "diffie", "dijkstra",
	"dirac", "driscoll", "dubinsky", "easley", "edison",
	"einstein", "elbakyan", "elgamal", "elion", "ellis",
	"engelbart", "euclid", "euler", "faraday", "feistel",
	"fermat", "fermi", "feynman", "franklin", "gagarin",
	"galileo", "galois", "gates", "goldberg", "goldstine",
	"goldwasser", "golick", "goodall", "gould", "greider",
	"grothendieck", "haibt", "hamilton", "haslett", "hawking",
	"heisenberg", "hellman", "hertz", "heyrovsky", "hodgkin",
	"hofstadter", "hoover", "hopper", "hugle", "hypatia",
	"ishizaka", "jackson", "jang", "jennings", "jepsen",
	"johnson", "joliot", "jones", "kalam", "kapitsa",
	"kare", "keldysh", "keller", "kepler", "khayyam",
	"khorana", "kilby", "kirch", "knuth", "kowalevski",
	"lalande", "lamarr", "lamport", "leakey", "leavitt",
	"lichterman", "liskov", "lovelace", "lumiere", "mahavira",
	"margulis", "matsumoto", "maxwell", "mayer", "mccarthy",
	"mcclintock", "mclaren", "mclean", "mcnulty", "mendel",
	"mendeleev", "meitner", "meninsky", "merkle", "mestorf",
	"mirzakhani", "montalcini", "moore", "morse", "murdock",
	"moser", "napier", "nash", "neumann", "newton",
	"nightingale", "nobel", "noether", "northcutt", "noyce",
	"panini", "pare", "pascal", "pasteur", "payne",
	"perlman", "pike", "poincare", "poitras", "proskuriakova",
	"ptolemy", "raman", "ramanujan", "ride", "ritchie",
	"robinson", "roentgen", "rosalind", "rubin", "saha",
	"sammet", "sanderson", "satoshi", "shamir", "shannon",
	"shaw", "shirley", "shockley", "shtern", "sinoussi",
	"snyder", "solomon", "spence", "stonebraker", "sutherland",
	"swanson", "swartz", "swirles", "taussig", "tesla",
	"tharp", "thompson", "torvalds", "turing", "varahamihira",
	"vaughan", "villani", "visvesvaraya", "volhard", "wescoff",
	"wilbur", "wiles", "williams", "williamson", "wilson",
	"wing", "wittgenstein", "wright", "wu", "yalow",
	"yonath", "zhukovsky",
}

// NewID generates a 64-character hex string (like a sha256 digest without the prefix).
func NewID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("idgen: failed to read random bytes: %v", err))
	}
	return hex.EncodeToString(b)
}

// ShortID returns the first 12 characters of a full ID.
func ShortID(id string) string {
	if len(id) <= 12 {
		return id
	}
	return id[:12]
}

// NewName generates a random friendly name like "happy_einstein".
func NewName() string {
	adj := randomElement(adjectives)
	noun := randomElement(nouns)
	return fmt.Sprintf("%s_%s", adj, noun)
}

func randomElement(slice []string) string {
	b := make([]byte, 1)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return slice[int(b[0])%len(slice)]
}
