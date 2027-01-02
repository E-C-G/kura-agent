// Package sysrestore remet en place l'archive du système (préparation system, EVO-24) :
// extraction de system.tar.gz et application du manifeste des droits, sous une racine
// donnée (/, ou une machine montée à part). Linux seulement.
//
// L'archive vient du bucket : qui détient sa clé et le destinataire public peut en
// fabriquer une. Elle est donc lue une première fois en entier avant toute écriture, et
// rien n'est jamais écrit à travers un lien : chaque dossier est ouvert depuis son parent,
// et les opérations portent sur un nom simple dans ce dossier ouvert.
package sysrestore
