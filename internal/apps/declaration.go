package apps

import (
	"math"
	"slices"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordstore"
)

func (c Collection) Declaration() recordstore.Declaration {
	fields := make(map[string]recordstore.Field, len(c.Fields))
	for _, f := range c.Fields {
		fields[f.Name] = f.declared()
	}
	return recordstore.Declaration{Fields: fields, Scope: access.ScopeAll}
}

const maxSafe = 1<<53 - 1

func safe(bound *float64) *float64 {
	if bound == nil || math.Abs(*bound) > maxSafe {
		return nil
	}
	return bound
}

func limit(n int) *float64 {
	v := float64(n)
	return &v
}

func (f Field) declared() recordstore.Field {
	out := recordstore.Field{Required: f.Required}
	switch f.Type {
	case TypeString, TypeBarcode:
		out.Type, out.Max = recordstore.String, limit(cmpOr(f.MaxLength, DefaultMaxLength))
	case TypeNumber:
		out.Type, out.Min, out.Max = recordstore.Number, safe(f.Min), safe(f.Max)
	case TypeBoolean:
		out.Type = recordstore.Boolean
	case TypeDate:
		out.Type = recordstore.Date
	case TypeTime:
		out.Type = recordstore.Time
	case TypeChoice:
		out.Type, out.Options = recordstore.String, slices.Clone(f.Options)
	case TypeAttachment:
		out.Type, out.Max = recordstore.Attachment, limit(cmpOr(f.MaxFiles, DefaultMaxFiles))
	case TypeLocation:
		out.Type = recordstore.Location
	case TypeSignature:
		out.Type = recordstore.Signature
	}
	return out
}
