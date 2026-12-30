package protocol

import "testing"

func TestSlugifyTransliteration(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxLen   int
		fallback string
		want     string
	}{
		{
			name:     "turkish lowercase and uppercase",
			input:    "Kullanıcı Giriş Çıkış Öğelerini Güncelle",
			maxLen:   0,
			fallback: "work",
			want:     "kullanici-giris-cikis-ogelerini-guncelle",
		},
		{
			name:     "turkish dotted and dotless I",
			input:    "İŞLEM IŞIK İstanbul ılık",
			maxLen:   0,
			fallback: "work",
			want:     "islem-isik-istanbul-ilik",
		},
		{
			name:     "decomposed NFD turkish and accents",
			input:    "I\u0307stanbul u\u0308zerinde c\u0327alıs\u0327ma",
			maxLen:   0,
			fallback: "work",
			want:     "istanbul-uzerinde-calisma",
		},
		{
			name:     "german umlauts and eszett",
			input:    "Übergröße Straße für Äpfel",
			maxLen:   0,
			fallback: "work",
			want:     "ubergrosse-strasse-fur-apfel",
		},
		{
			name:     "spanish and french accents",
			input:    "Diseño de página: résumé & naïve",
			maxLen:   0,
			fallback: "work",
			want:     "diseno-de-pagina-resume-naive",
		},
		{
			name:     "branch maxLen truncation trims trailing dash",
			input:    "Kullanıcı Giriş Çıkış Öğelerini Güncelle ve Test Et",
			maxLen:   40,
			fallback: "work",
			want:     "kullanici-giris-cikis-ogelerini-guncelle",
		},
		{
			name:     "empty and punctuation-only fallback",
			input:    "   !!! --- ???   ",
			maxLen:   40,
			fallback: "work",
			want:     "work",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Slugify(tc.input, tc.maxLen, tc.fallback)
			if got != tc.want {
				t.Fatalf("Slugify(%q, %d, %q) = %q, want %q", tc.input, tc.maxLen, tc.fallback, got, tc.want)
			}
		})
	}
}
