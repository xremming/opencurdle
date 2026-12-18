package render

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/hashicorp/hcl/v2/hclwrite"
	"github.com/zclconf/go-cty/cty"
)

// TypeString writes ty as a type constraint in OpenTofu's syntax, including
// the optional attributes of object types and their defaults.
// typeexpr.TypeString drops both, which would declare a different type from
// the one the author wrote. Otherwise the output matches typeexpr.TypeString,
// so that generated files do not change for types without them, except that
// an attribute named for never comes first.
func TypeString(ty cty.Type, defaults *typeexpr.Defaults) (string, error) {
	switch ty {
	case cty.String:
		return "string", nil
	case cty.Bool:
		return "bool", nil
	case cty.Number:
		return "number", nil
	case cty.DynamicPseudoType:
		return "any", nil
	}

	child := func(key string) *typeexpr.Defaults {
		if defaults == nil {
			return nil
		}
		return defaults.Children[key]
	}

	switch {
	case ty.IsCollectionType():
		// Collections have a single element type, whose defaults are stored
		// under the empty key.
		elem, err := TypeString(ty.ElementType(), child(""))
		if err != nil {
			return "", err
		}
		switch {
		case ty.IsListType():
			return "list(" + elem + ")", nil
		case ty.IsSetType():
			return "set(" + elem + ")", nil
		default:
			return "map(" + elem + ")", nil
		}

	case ty.IsObjectType():
		atys := ty.AttributeTypes()
		names := make([]string, 0, len(atys))
		for name := range atys {
			names = append(names, name)
		}
		sort.Strings(names)
		// HCL reads "{for" as the start of a for expression, and a type
		// constraint cannot quote the name, so the attribute for must not
		// come first. The order of attributes does not change the type.
		if len(names) > 1 && names[0] == forKeyword {
			names[0], names[1] = names[1], names[0]
		}

		attrs := make([]string, 0, len(names))
		for _, name := range names {
			aty, err := TypeString(atys[name], child(name))
			if err != nil {
				return "", err
			}
			if ty.AttributeOptional(name) {
				if def, ok := defaultValue(defaults, name); ok {
					literal, err := valueLiteral(def)
					if err != nil {
						return "", fmt.Errorf("default of the attribute %q: %w", name, err)
					}
					aty = "optional(" + aty + ", " + literal + ")"
				} else {
					aty = "optional(" + aty + ")"
				}
			}
			// OpenTofu reads a quoted attribute name in a type constraint
			// as an error, so no constraint can declare such an attribute,
			// nor an object type whose only attribute is for.
			if !hclsyntax.ValidIdentifier(name) || len(names) == 1 && name == forKeyword {
				return "", fmt.Errorf("the attribute name %q cannot be written in a type constraint", name)
			}
			attrs = append(attrs, name+"="+aty)
		}
		return "object({" + strings.Join(attrs, ",") + "})", nil

	case ty.IsTupleType():
		elems := make([]string, 0, ty.Length())
		for i, ety := range ty.TupleElementTypes() {
			elem, err := TypeString(ety, child(strconv.Itoa(i)))
			if err != nil {
				return "", err
			}
			elems = append(elems, elem)
		}
		return "tuple([" + strings.Join(elems, ",") + "])", nil
	}

	return "", fmt.Errorf("the type %s cannot be written in OpenTofu's syntax", ty.FriendlyName())
}

// forKeyword starts a for expression when it follows the opening brace of an
// object, so a key or an attribute with that name cannot be written bare
// there. No other name is read as anything but a name in that position.
const forKeyword = "for"

func defaultValue(defaults *typeexpr.Defaults, name string) (cty.Value, bool) {
	if defaults == nil {
		return cty.NilVal, false
	}
	v, ok := defaults.DefaultValues[name]

	return v, ok
}

// valueLiteral writes v as an HCL literal on one line, for the default of an
// optional attribute.
func valueLiteral(v cty.Value) (string, error) {
	if v.IsMarked() {
		return "", fmt.Errorf("a default cannot come from a secret or another stack's output")
	}
	if v.IsNull() {
		return "null", nil
	}
	if !v.IsKnown() {
		return "", fmt.Errorf("the default is not known")
	}

	ty := v.Type()
	switch {
	case ty.IsPrimitiveType():
		// TokensForValue quotes strings and escapes template sequences, so
		// a default cannot be read as an interpolation.
		return string(hclwrite.TokensForValue(v).Bytes()), nil
	case ty.IsListType() || ty.IsSetType() || ty.IsTupleType():
		elems := []string{}
		for _, elem := range v.AsValueSlice() {
			literal, err := valueLiteral(elem)
			if err != nil {
				return "", err
			}
			elems = append(elems, literal)
		}
		return "[" + strings.Join(elems, ", ") + "]", nil
	case ty.IsMapType() || ty.IsObjectType():
		elems := v.AsValueMap()
		keys := make([]string, 0, len(elems))
		for key := range elems {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		attrs := make([]string, 0, len(keys))
		for _, key := range keys {
			literal, err := valueLiteral(elems[key])
			if err != nil {
				return "", err
			}
			name := key
			// HCL reads "{for" as the start of a for expression, so a key
			// named for is quoted wherever it comes.
			if !hclsyntax.ValidIdentifier(key) || key == forKeyword {
				name = string(hclwrite.TokensForValue(cty.StringVal(key)).Bytes())
			}
			attrs = append(attrs, name+" = "+literal)
		}
		return "{" + strings.Join(attrs, ", ") + "}", nil
	}

	return "", fmt.Errorf("a value of type %s cannot be written as a literal", ty.FriendlyName())
}
