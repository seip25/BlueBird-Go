package validate

import (
	"strings"
	"sync"

	"github.com/seip25/bluebird-go/config"
)

var (
	msgMu    sync.RWMutex
	messages = map[string]map[string]string{
		"es": {
			"required":     "El campo {field} es obligatorio",
			"min.string":   "El campo {field} debe tener al menos {param} caracteres",
			"max.string":   "El campo {field} no puede superar los {param} caracteres",
			"len.string":   "El campo {field} debe tener {param} caracteres",
			"min.number":   "El campo {field} debe ser como mínimo {param}",
			"max.number":   "El campo {field} debe ser como máximo {param}",
			"len.number":   "El campo {field} debe ser {param}",
			"min.list":     "El campo {field} debe tener al menos {param} elementos",
			"max.list":     "El campo {field} no puede tener más de {param} elementos",
			"len.list":     "El campo {field} debe tener {param} elementos",
			"gt":           "El campo {field} debe ser mayor que {param}",
			"gte":          "El campo {field} debe ser mayor o igual que {param}",
			"lt":           "El campo {field} debe ser menor que {param}",
			"lte":          "El campo {field} debe ser menor o igual que {param}",
			"email":        "El campo {field} debe ser un email válido",
			"url":          "El campo {field} debe ser una URL válida",
			"number":       "El campo {field} debe ser un número",
			"numeric":      "El campo {field} debe ser un número",
			"integer":      "El campo {field} debe ser un número entero",
			"alpha":        "El campo {field} solo puede contener letras",
			"alphanumeric": "El campo {field} solo puede contener letras y números",
			"alpha_dash":   "El campo {field} solo puede contener letras, números, guiones y guiones bajos",
			"alpha_space":  "El campo {field} solo puede contener letras y espacios",
			"boolean":      "El campo {field} debe ser verdadero o falso",
			"date":         "El campo {field} debe ser una fecha válida (AAAA-MM-DD)",
			"datetime":     "El campo {field} debe ser una fecha y hora válida",
			"uuid":         "El campo {field} debe ser un UUID válido",
			"ip":           "El campo {field} debe ser una IP válida",
			"in":           "El campo {field} debe ser uno de: {param}",
			"not_in":       "El valor de {field} no está permitido",
			"equals":       "El campo {field} debe ser {param}",
			"match":        "El campo {field} no coincide",
			"password":     "La contraseña debe tener al menos 8 caracteres, una mayúscula, una minúscula y un número",
			"pattern":      "El formato de {field} no es válido",
			"regex":        "El formato de {field} no es válido",
			"phone":        "El campo {field} debe ser un teléfono válido",
			"slug":         "El campo {field} solo puede contener minúsculas, números y guiones",
			"default":      "El campo {field} no es válido",
		},
		"en": {
			"required":     "The {field} field is required",
			"min.string":   "The {field} field must be at least {param} characters",
			"max.string":   "The {field} field may not be greater than {param} characters",
			"len.string":   "The {field} field must be {param} characters",
			"min.number":   "The {field} field must be at least {param}",
			"max.number":   "The {field} field may not be greater than {param}",
			"len.number":   "The {field} field must be {param}",
			"min.list":     "The {field} field must have at least {param} items",
			"max.list":     "The {field} field may not have more than {param} items",
			"len.list":     "The {field} field must have {param} items",
			"gt":           "The {field} field must be greater than {param}",
			"gte":          "The {field} field must be greater than or equal to {param}",
			"lt":           "The {field} field must be less than {param}",
			"lte":          "The {field} field must be less than or equal to {param}",
			"email":        "The {field} field must be a valid email address",
			"url":          "The {field} field must be a valid URL",
			"number":       "The {field} field must be a number",
			"numeric":      "The {field} field must be a number",
			"integer":      "The {field} field must be an integer",
			"alpha":        "The {field} field may only contain letters",
			"alphanumeric": "The {field} field may only contain letters and numbers",
			"alpha_dash":   "The {field} field may only contain letters, numbers, dashes and underscores",
			"alpha_space":  "The {field} field may only contain letters and spaces",
			"boolean":      "The {field} field must be true or false",
			"date":         "The {field} field must be a valid date (YYYY-MM-DD)",
			"datetime":     "The {field} field must be a valid date and time",
			"uuid":         "The {field} field must be a valid UUID",
			"ip":           "The {field} field must be a valid IP address",
			"in":           "The {field} field must be one of: {param}",
			"not_in":       "The selected {field} is not allowed",
			"equals":       "The {field} field must be {param}",
			"match":        "The {field} field does not match",
			"password":     "The password must be at least 8 characters with an uppercase letter, a lowercase letter and a number",
			"pattern":      "The {field} format is invalid",
			"regex":        "The {field} format is invalid",
			"phone":        "The {field} field must be a valid phone number",
			"slug":         "The {field} field may only contain lowercase letters, numbers and dashes",
			"default":      "The {field} field is invalid",
		},
		"pt": {
			"required":     "O campo {field} é obrigatório",
			"min.string":   "O campo {field} deve ter pelo menos {param} caracteres",
			"max.string":   "O campo {field} não pode ter mais de {param} caracteres",
			"min.number":   "O campo {field} deve ser no mínimo {param}",
			"max.number":   "O campo {field} deve ser no máximo {param}",
			"email":        "O campo {field} deve ser um email válido",
			"url":          "O campo {field} deve ser uma URL válida",
			"number":       "O campo {field} deve ser um número",
			"integer":      "O campo {field} deve ser um número inteiro",
			"alpha":        "O campo {field} só pode conter letras",
			"alphanumeric": "O campo {field} só pode conter letras e números",
			"date":         "O campo {field} deve ser uma data válida",
			"in":           "O campo {field} deve ser um de: {param}",
			"match":        "O campo {field} não confere",
			"password":     "A senha deve ter pelo menos 8 caracteres, uma maiúscula, uma minúscula e um número",
			"pattern":      "O formato de {field} é inválido",
			"default":      "O campo {field} é inválido",
		},
		"fr": {
			"required":     "Le champ {field} est obligatoire",
			"min.string":   "Le champ {field} doit contenir au moins {param} caractères",
			"max.string":   "Le champ {field} ne peut pas dépasser {param} caractères",
			"min.number":   "Le champ {field} doit être au moins {param}",
			"max.number":   "Le champ {field} ne peut pas dépasser {param}",
			"email":        "Le champ {field} doit être une adresse email valide",
			"url":          "Le champ {field} doit être une URL valide",
			"number":       "Le champ {field} doit être un nombre",
			"integer":      "Le champ {field} doit être un entier",
			"alpha":        "Le champ {field} ne peut contenir que des lettres",
			"alphanumeric": "Le champ {field} ne peut contenir que des lettres et des chiffres",
			"date":         "Le champ {field} doit être une date valide",
			"in":           "Le champ {field} doit être l'un de : {param}",
			"match":        "Le champ {field} ne correspond pas",
			"password":     "Le mot de passe doit contenir au moins 8 caractères, une majuscule, une minuscule et un chiffre",
			"pattern":      "Le format de {field} est invalide",
			"default":      "Le champ {field} est invalide",
		},
	}
)

// SetMessage overrides (or adds) the message of a rule for a language.
// Keys for size rules are "min.string", "min.number", "min.list" (also max/len).
func SetMessage(lang, rule, text string) {
	msgMu.Lock()
	defer msgMu.Unlock()
	if messages[lang] == nil {
		messages[lang] = map[string]string{}
	}
	messages[lang][rule] = text
}

func message(lang, key, field, param string) string {
	if lang == "" {
		lang = config.Get("LANG_DEFAULT", "es")
	}
	if len(lang) > 2 {
		lang = lang[:2]
	}
	msgMu.RLock()
	text := lookupMsg(lang, key)
	if text == "" {
		text = lookupMsg("en", key)
	}
	msgMu.RUnlock()
	return strings.NewReplacer("{field}", field, "{param}", param).Replace(text)
}

func lookupMsg(lang, key string) string {
	m := messages[lang]
	if m == nil {
		return ""
	}
	if t, ok := m[key]; ok {
		return t
	}
	base, _, _ := strings.Cut(key, ".")
	if t, ok := m[base+".string"]; ok && base != key {
		return t
	}
	if t, ok := m[base]; ok {
		return t
	}
	return m["default"]
}
